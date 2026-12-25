package commands

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/nicolasacchi/clicore/cierrors"
	"github.com/spf13/cobra"

	"github.com/nicolasacchi/stx/internal/client"
	"github.com/nicolasacchi/stx/internal/output"
)

var containersCmd = &cobra.Command{
	Use:   "containers",
	Short: "Manage Stape containers",
}

var containersListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all containers in the workspace",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, _, err := getClient()
		if err != nil {
			return err
		}
		data, err := c.ListContainers(ctx(), limitFlag)
		if err != nil {
			return err
		}
		return output.PrintData("containers.list", data, jsonFlag, jqFlag)
	},
}

var containersGetCmd = &cobra.Command{
	Use:   "get <container>",
	Short: "Get a single container by identifier",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, creds, err := getClient()
		if err != nil {
			return err
		}
		id, err := resolveContainer(args, creds)
		if err != nil {
			return err
		}
		data, err := c.GetContainer(ctx(), id)
		if err != nil {
			return err
		}
		return output.PrintData("containers.get", data, jsonFlag, jqFlag)
	},
}

// --- Create ---

var (
	containersCreateFromFile string
)

var containersCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new container (DESTRUCTIVE — requires --yes)",
	Long: `Create a Stape container.

Body must satisfy ContainerCreateForm: required fields are
name, code (≥64 chars), codeSettings and zone. Stape's EU API also requires
anonymizeOptions; the form of the global one does not have it.
codeSettings.platform is one of wordpress, magento, shopify, bigCommerce,
prestaShop, wix, salla, odoo, drupal, shopware, squarespace, nuvemshop, other.
Pass the full payload via --from-file <path> (JSON).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := confirmDestructive("POST", "/api/v2/containers"); err != nil {
			return err
		}
		body, err := readBodyFile(containersCreateFromFile)
		if err != nil {
			return err
		}
		c, _, err := getClient()
		if err != nil {
			return err
		}
		var raw json.RawMessage = body
		data, err := c.CreateContainer(ctx(), raw)
		if err != nil {
			return err
		}
		return output.PrintData("containers.create", data, jsonFlag, jqFlag)
	},
}

// --- Update ---

var (
	containersUpdateFromFile string
	containersUpdateName     string
)

var containersUpdateCmd = &cobra.Command{
	Use:   "update <id>",
	Short: "Update a container (DESTRUCTIVE — requires --yes; PUT is full-document replace)",
	Long: `Update a Stape container.

Two mutually-exclusive modes:
  --from-file <path>   PUT the JSON file contents directly.
  --name <new>          GET the container, replace name, PUT it back.

Stape PUT is full-document replace — partial PATCH is not supported.

--name refuses when the update could lose something: the container has a Google
service account, whose credentials Stape does not return, or its answer lacks a
field of the form, codeSettings and (in the EU region) anonymizeOptions included.
Use --from-file then, with the complete form.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if (containersUpdateFromFile == "") == (containersUpdateName == "") {
			return fmt.Errorf("specify exactly one of --from-file or --name")
		}
		if err := confirmDestructive("PUT", "/api/v2/containers/"+id); err != nil {
			return err
		}
		c, creds, err := getClient()
		if err != nil {
			return err
		}
		var body json.RawMessage
		if containersUpdateFromFile != "" {
			b, err := readBodyFile(containersUpdateFromFile)
			if err != nil {
				return err
			}
			body = b
		} else {
			// GET → mutate → PUT
			current, err := c.GetContainer(ctx(), id)
			if err != nil {
				return fmt.Errorf("fetch current: %w", err)
			}
			b, err := projectUpdateForm(current, containersUpdateName, creds.Region)
			if err != nil {
				return err
			}
			body = b
		}
		data, err := c.UpdateContainer(ctx(), id, body)
		if err != nil {
			return err
		}
		return output.PrintData("containers.update", data, jsonFlag, jqFlag)
	},
}

// projectUpdateForm extracts ContainerUpdateForm fields from a GetContainer
// response (which is wrapped in {"body": {...}}) and applies a name mutation.
// PUT replaces the whole container: a field that the answer lacks would go back
// to its default, so that is an error.
func projectUpdateForm(getResp []byte, newName, region string) ([]byte, error) {
	var wrapper struct {
		Body map[string]any `json:"body"`
	}
	if err := json.Unmarshal(getResp, &wrapper); err != nil {
		return nil, fmt.Errorf("parse GET response: %w", err)
	}
	if wrapper.Body == nil {
		return nil, fmt.Errorf("GET response missing body")
	}
	refuse := func(why string) error {
		return &cierrors.APIError{
			Status: http.StatusUnprocessableEntity, // exit 3
			Kind:   "validation",
			Detail: "nothing was changed: " + why,
			Hint:   "use --from-file with the complete form",
		}
	}
	if on, ok := wrapper.Body["serviceAccountEnabled"].(bool); !ok || on {
		return nil, refuse("the update replaces the whole container and would drop its serviceAccountCredentials, which Stape does not return")
	}
	form := map[string]any{}
	for _, k := range []string{
		"name", "code", "codeSettings",
		"geoHeaders", "xmlToJsonEnabled", "delayEnabled",
		"stapeUserIdHeaderEnabled", "botIndexEnabled", "userAgentHeaders",
	} {
		v, ok := wrapper.Body[k]
		if !ok {
			return nil, refuse(fmt.Sprintf("Stape did not return %q, and the update would reset it", k))
		}
		if v != nil {
			form[k] = v
		}
	}
	settings, ok := form["codeSettings"].(map[string]any)
	if !ok {
		return nil, refuse("Stape did not return the codeSettings, which the update needs")
	}
	for _, k := range codeSettingsFields {
		if _, ok := settings[k]; !ok {
			return nil, refuse(fmt.Sprintf("Stape did not return %q, and the update would reset it", "codeSettings."+k))
		}
	}
	maps.DeleteFunc(settings, func(k string, _ any) bool { return !slices.Contains(codeSettingsFields, k) })
	// Only the EU form has anonymizeOptions. It is null while the anonymizer has none.
	if region != "global" {
		v, ok := wrapper.Body["anonymizeOptions"]
		if !ok || (v == nil && wrapper.Body["anonymizerEnabled"] == true) {
			return nil, refuse("Stape did not return the \"anonymizeOptions\", and the update would reset them")
		}
		if v != nil {
			form["anonymizeOptions"] = v
		}
	}
	if newName != "" {
		form["name"] = newName
	}
	return json.Marshal(form)
}

// codeSettingsFields are the fields of codeSettings in the update form.
var codeSettingsFields = []string{
	"domain", "webGtmId", "platform", "userIdentifierType", "userIdentifierValue",
	"htmlAttribute", "useCookieKeeper", "customProxyPath",
}

// --- Delete ---

var (
	containersDeleteReasonSetup  string
	containersDeleteReasonCancel string
)

var containersDeleteCmd = &cobra.Command{
	Use:   "delete <id>",
	Short: "Delete a container (DESTRUCTIVE — requires --yes)",
	Long: `Delete a Stape container.

By default sends an empty body (cancelReason is form-level optional in the spec).
If Stape rejects with 400, populate the reason arrays:

  stx containers delete <id> --yes \
    --reason-setup ga,other \
    --reason-cancel use,price`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if err := confirmDestructive("DELETE", "/api/v2/containers/"+id); err != nil {
			return err
		}
		c, _, err := getClient()
		if err != nil {
			return err
		}
		var body any
		if containersDeleteReasonSetup != "" || containersDeleteReasonCancel != "" {
			body = client.SubscriptionCancelForm{
				CancelReason: &client.SubscriptionCancelReason{
					Setup:  parseReasons(containersDeleteReasonSetup),
					Cancel: parseReasons(containersDeleteReasonCancel),
				},
			}
		}
		data, err := c.DeleteContainer(ctx(), id, body)
		if err != nil {
			// Helpful hint for the canonical 400
			if strings.Contains(err.Error(), "400") && body == nil {
				return fmt.Errorf("%w\nhint: Stape may require cancel reasons. Try:\n  stx containers delete %s --yes --reason-setup ga,other --reason-cancel use,price", err, id)
			}
			return err
		}
		return output.PrintData("containers.delete", data, jsonFlag, jqFlag)
	},
}

func parseReasons(csv string) []client.OptionForm {
	if csv == "" {
		return []client.OptionForm{}
	}
	parts := strings.Split(csv, ",")
	out := make([]client.OptionForm, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, client.OptionForm{Type: p})
	}
	return out
}

// --- Transfer ---

var containersTransferEmail string

var containersTransferCmd = &cobra.Command{
	Use:   "transfer <id>",
	Short: "Transfer a container to another user (DESTRUCTIVE — requires --yes)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if containersTransferEmail == "" {
			return fmt.Errorf("--email required")
		}
		if err := confirmDestructive("PUT", "/api/v2/containers/"+id+"/transfer"); err != nil {
			return err
		}
		c, _, err := getClient()
		if err != nil {
			return err
		}
		data, err := c.TransferContainer(ctx(), id, containersTransferEmail)
		if err != nil {
			return err
		}
		return output.PrintData("containers.transfer", data, jsonFlag, jqFlag)
	},
}

func init() {
	containersCreateCmd.Flags().StringVar(&containersCreateFromFile, "from-file", "", "Path to JSON body (ContainerCreateForm)")
	_ = containersCreateCmd.MarkFlagRequired("from-file")

	containersUpdateCmd.Flags().StringVar(&containersUpdateFromFile, "from-file", "", "Path to JSON body (ContainerUpdateForm) — full-document replace")
	containersUpdateCmd.Flags().StringVar(&containersUpdateName, "name", "", "New name (GET-then-PUT mutation)")

	containersDeleteCmd.Flags().StringVar(&containersDeleteReasonSetup, "reason-setup", "", "Comma-separated cancelReason.setup types (e.g. ga,other)")
	containersDeleteCmd.Flags().StringVar(&containersDeleteReasonCancel, "reason-cancel", "", "Comma-separated cancelReason.cancel types (e.g. use,price)")

	containersTransferCmd.Flags().StringVar(&containersTransferEmail, "email", "", "Email of the new owner (required)")
	_ = containersTransferCmd.MarkFlagRequired("email")

	containersCmd.AddCommand(
		containersListCmd, containersGetCmd,
		containersCreateCmd, containersUpdateCmd, containersDeleteCmd, containersTransferCmd,
	)
}
