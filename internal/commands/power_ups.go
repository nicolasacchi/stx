package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/nicolasacchi/clicore/cierrors"
	"github.com/spf13/cobra"
	"github.com/tidwall/gjson"

	"github.com/nicolasacchi/stx/internal/client"
	"github.com/nicolasacchi/stx/internal/output"
)

var powerUpsCmd = &cobra.Command{
	Use:   "power-ups",
	Short: "Inspect and toggle container power-ups",
	Long: `Container power-ups: ad-blocker, anonymizer, cookie-keeper, custom-loader, …

20 typed PATCH subcommands (Tier A — toggle only, Tier B — toggle + --options-file)
plus the ` + "`get`" + ` dispatch.`,
}

var powerUpsGetCmd = &cobra.Command{
	Use:   "get <container> <type>",
	Short: "Get the state of a single power-up",
	Long: `Read the configuration + active state of one power-up type.

Type names match the spec exactly (kebab-case): ad-blocker, anonymizer,
block-request-by-ip, bot-detection, bot-index, click-id-restorer,
cookie-keeper, custom-loader, dedicated-ip, enricher, geo-headers,
preview-header-config, product-feed, proxy-files, request-delay,
schedule, service-account, user-agent-headers, user-id, xml-to-json.

Stape serves the options of some types only, such as click-id-restorer and
preview-header-config. For the others the state comes from the container:
isActive without options, and a note on stderr.

CLI alias: header-config -> preview-header-config.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		container, kind := args[0], args[1]
		// Brief alias accepted by CLI
		if kind == "header-config" {
			kind = "preview-header-config"
		}
		// Normalise to kebab-case (be permissive about underscores/spaces)
		kind = strings.ReplaceAll(kind, "_", "-")
		flag, ok := powerUpFlags[kind]
		if !ok {
			return &cierrors.APIError{
				Status: http.StatusUnprocessableEntity, // exit 3
				Kind:   "validation",
				Detail: fmt.Sprintf("unknown power-up type %q", args[1]),
				Hint:   "use one of " + strings.Join(slices.Sorted(maps.Keys(powerUpFlags)), ", "),
			}
		}
		c, _, err := getClient()
		if err != nil {
			return err
		}
		data, err := c.GetPowerUp(ctx(), container, kind)
		var notFound *client.APIError
		if errors.As(err, &notFound) && notFound.StatusCode == http.StatusNotFound {
			if state, ok := powerUpState(c, container, kind, flag); ok {
				_, _ = fmt.Fprintf(os.Stderr, "note: Stape returned no options for %s; isActive comes from the container\n", kind)
				data, err = state, nil
			}
		}
		if err != nil {
			return err
		}
		return output.PrintData("power-ups.get", data, jsonFlag, jqFlag)
	},
}

// powerUpFlags maps each power-up type to its field in the container's powerUps.
var powerUpFlags = map[string]string{
	"ad-blocker":            "adBlocker",
	"anonymizer":            "anonymizer",
	"block-request-by-ip":   "blockRequestByIp",
	"bot-detection":         "botDetection",
	"bot-index":             "botIndex",
	"click-id-restorer":     "clickIdRestorer",
	"cookie-keeper":         "cookieKeeper",
	"custom-loader":         "customLoader",
	"dedicated-ip":          "dedicatedIp",
	"enricher":              "enricher",
	"geo-headers":           "geoHeaders",
	"preview-header-config": "previewHeaderConfig",
	"product-feed":          "productFeed",
	"proxy-files":           "fileProxy",
	"request-delay":         "requestDelay",
	"schedule":              "schedule",
	"service-account":       "serviceAccount",
	"user-agent-headers":    "userAgentInfo",
	"user-id":               "userId",
	"xml-to-json":           "xmlToJson",
}

// powerUpState reads the state of a power-up from its container: the power-ups
// endpoint answers 404 for most types, active or not. ok is false when the
// container cannot be read or does not have the field.
func powerUpState(c *client.Client, container, kind, flag string) (state []byte, ok bool) {
	data, err := c.GetContainer(ctx(), container)
	if err != nil {
		return nil, false
	}
	active := gjson.GetBytes(data, "body.powerUps."+flag)
	if !active.IsBool() {
		return nil, false
	}
	return fmt.Appendf(nil, `{"body":{"type":%q,"isActive":%t}}`, kind, active.Bool()), true
}

// powerUpType describes the PATCH form of one power-up type.
type powerUpType struct {
	name     string
	options  string // shape of "options" for the help; empty when the form has none
	required bool   // the form marks options as required, also with isActive false
	note     string // added to the help
	aliases  []string
}

// Tier A has only isActive (custom-loader has a flag of its own); Tier B adds options.
var powerUpTypes = []powerUpType{
	{name: "ad-blocker"},
	{name: "bot-index"},
	{name: "custom-loader", note: "--use-adblock-bypass turns the ad-block bypass of the loader on or off (=false); without\nit the bypass stays as it is. Switching the loader off also turns the bypass off."},
	{name: "geo-headers"},
	{name: "request-delay"},
	{name: "user-agent-headers"},
	{name: "xml-to-json"},

	{name: "anonymizer", required: true, options: `{"sp_ip": "n|a|s|m", "cid": "n|a|s", "uid": "n|r", "sid": "n|r", …}
(every field of the form is required: see ContainerAnonymizeFormType in internal/openapi/spec.json)`},
	{name: "block-request-by-ip", options: `{"blockJsLoading": false, "sourceIps": "192.0.2.1,192.0.2.2"}
(blockJsLoading is required, sourceIps is not)`},
	{name: "bot-detection", required: true, options: `{"behaviour": "addHeaders|blockRequests"}`},
	{name: "click-id-restorer", options: `{"googleClickId": "gid", "microsoftClickId": null,
 "customParams": [{"nameInUrl": "x", "restoreAs": "gclid"}]}
(all three are required; the click ids can be null)`},
	{name: "cookie-keeper", required: true, options: `{"standard": {"stape": true, "ga": false},
 "custom": [{"name": "my_cookie", "t": 30, "enabled": true}], "bannerDismissed": false}
(all three are required; t is the lifetime in days)`,
		note: "Stape marks this endpoint as deprecated, in favour of a v3 one that stx does not use."},
	{name: "dedicated-ip", required: true, options: `{"contactEmail": "ops@example.com"}`},
	{name: "enricher", options: `{"sources": {"cookies": {"enabled": true, "requiresConsent": false},
             "store": {"enabled": true, "requiresConsent": false}},
 "params": {"email": true, "phone": true, "fullName": true, "dateOfBirth": true, "gender": true,
            "geo": true, "address": true, "postalCode": true, "commonCookies": true, "externalId": true},
 "nativeKeys": true}
(every field is required)`},
	{name: "preview-header-config", aliases: []string{"header-config"}, options: `{"header": "some-preview-header-some-preview-header-some-preview-header-some-preview", "ip": null, "path": null}
(only header is required, 60 to 80 characters)`},
	{name: "product-feed", options: `{"isSyncActive": true}`},
	{name: "proxy-files", required: true, options: `[{"originalFileUrl": "https://…", "customPath": "/path", "cacheMaxAge": 3600}]`},
	{name: "schedule", required: true, options: `[{"path": "/path", "frequencyType": "onceADay|everyHour", "hour": 3, "minute": 0,
  "domain": {"identifier": "…"}}]`},
	{name: "service-account", options: "the Google service-account credentials file, sent as a raw string and not parsed as JSON"},
	{name: "user-id", required: true, options: `{"crossDomainId": true}`,
		note: "Without --options-file, --on keeps the current crossDomainId and --off sends {}: Stape allows\ncrossDomainId only while the power-up is on."},
}

// registerPowerUpToggle registers the typed PATCH subcommand of one power-up.
func registerPowerUpToggle(parent *cobra.Command, p powerUpType) {
	var (
		on          bool
		off         bool
		optionsFile string
		bypass      bool
	)
	name, hasOptions := p.name, p.options != ""
	// user-id is the one type whose required options are known without a file.
	fileToEnable := p.required && name != "user-id"

	short := "Toggle power-up: " + name
	if hasOptions {
		short += " (Tier B — accepts --options-file)"
	} else {
		short += " (Tier A — toggle only)"
	}
	long := short + "\n\nDESTRUCTIVE — requires --yes."
	if hasOptions {
		long += "\n\nContents of --options-file:\n\n" + p.options
	}
	if fileToEnable {
		long += "\n\n--on needs --options-file. Stape requires the options also to switch the power-up off: without the file,\n--off reads the current ones and sends them back, and stops if Stape does not return them."
	}
	if p.note != "" {
		long += "\n\n" + p.note
	}

	cmd := &cobra.Command{
		Use:     name + " <container>",
		Short:   short,
		Long:    long,
		Aliases: p.aliases,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, creds, err := getClient()
			if err != nil {
				return err
			}
			id, err := resolveContainer(args, creds)
			if err != nil {
				return err
			}
			isActive, err := resolveOnOff(on, off)
			if err != nil {
				return err
			}
			body := map[string]any{"isActive": isActive}
			if cmd.Flags().Changed("use-adblock-bypass") {
				if bypass && !isActive {
					return fmt.Errorf("--use-adblock-bypass needs --on: switching the custom loader off turns the bypass off")
				}
				body["useAdblockBypass"] = bypass
			}
			if optionsFile == "" && isActive && fileToEnable {
				return fmt.Errorf("--options-file required when enabling %q (spec marks options required)", name)
			}
			if optionsFile != "" {
				raw, err := os.ReadFile(optionsFile)
				if err != nil {
					return fmt.Errorf("read %s: %w", optionsFile, err)
				}
				if name == "service-account" {
					// options is a raw string (credentials JSON blob) not a parsed object
					body["options"] = string(raw)
				} else {
					var opts any
					if err := json.Unmarshal(raw, &opts); err != nil {
						return fmt.Errorf("%s: invalid JSON: %w", optionsFile, err)
					}
					if opts == nil && p.required {
						return fmt.Errorf("%s: %q needs options, got null", optionsFile, name)
					}
					body["options"] = opts
				}
			}
			if err := confirmDestructive("PATCH", "/api/v2/containers/"+id+"/power-ups/"+name); err != nil {
				return err
			}
			if p.required && optionsFile == "" {
				if body["options"], err = currentOptions(c, id, name, isActive); err != nil {
					return err
				}
			}
			data, err := c.SwitchPowerUp(ctx(), id, name, body)
			if err != nil {
				return err
			}
			return output.PrintData("power-ups."+name, data, jsonFlag, jqFlag)
		},
	}
	cmd.Flags().BoolVar(&on, "on", false, "Enable the power-up")
	cmd.Flags().BoolVar(&off, "off", false, "Disable the power-up")
	if name == "custom-loader" {
		cmd.Flags().BoolVar(&bypass, "use-adblock-bypass", false, "Ad-block bypass of the loader, on or off (unset: stays as it is)")
	}
	if hasOptions {
		desc := "File with the options"
		if fileToEnable {
			desc += " (REQUIRED when enabling)"
		}
		cmd.Flags().StringVar(&optionsFile, "options-file", "", desc)
	}
	parent.AddCommand(cmd)
}

// currentOptions reads the options that a required-options form gets when the
// user gives none, so that the switch changes only isActive. What Stape does
// not return is an error: sending invented options could overwrite real ones.
func currentOptions(c *client.Client, id, name string, isActive bool) (any, error) {
	var opts any
	var err error
	switch name {
	case "user-id":
		if !isActive {
			return map[string]any{}, nil // crossDomainId cannot stay on without the power-up
		}
		var data []byte
		if data, err = c.GetContainer(ctx(), id); err == nil {
			if v := gjson.GetBytes(data, "body.stapeCrossDomainIdHeaderEnabled"); v.IsBool() {
				opts = map[string]any{"crossDomainId": v.Bool()}
			}
		}
	case "proxy-files":
		var data []byte
		if data, err = c.ListProxyFiles(ctx(), id); err == nil {
			opts = formRows(data, proxyFileRow)
		}
	case "schedule":
		var data []byte
		if data, err = c.ListSchedules(ctx(), id); err == nil {
			opts = formRows(data, scheduleRow)
		}
	default:
		var data []byte
		data, err = c.GetPowerUp(ctx(), id, name)
		var notFound *client.APIError
		if errors.As(err, &notFound) && notFound.StatusCode == http.StatusNotFound {
			err = nil // Stape serves the options of some types only: see powerUpState
		} else if v := gjson.GetBytes(data, "body.options"); err == nil && v.IsObject() {
			opts = json.RawMessage(v.Raw)
		}
		field := map[string]string{"anonymizer": "anonymizeOptions", "cookie-keeper": "cookieKeeperOptions"}[name]
		if err != nil || opts != nil || field == "" {
			break
		}
		if data, err = c.GetContainer(ctx(), id); err == nil {
			if v := gjson.GetBytes(data, "body."+field); v.IsObject() {
				opts = json.RawMessage(v.Raw)
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("nothing was changed: cannot read the current options of %s (to skip the read, use --options-file): %w", name, err)
	}
	if opts == nil {
		return nil, &cierrors.APIError{
			Status: http.StatusUnprocessableEntity, // exit 3
			Kind:   "validation",
			Detail: fmt.Sprintf("nothing was changed: Stape requires the options of %s and does not return the current ones", name),
			Hint:   "pass them with --options-file: see 'stx power-ups " + name + " --help' for the contents",
		}
	}
	return opts, nil
}

// formRows turns the rows of a list answer into the rows of its form. It
// returns nil when the answer has no list, or a row lacks a required field.
func formRows(data []byte, form func(gjson.Result) map[string]any) any {
	list := gjson.GetBytes(data, "body")
	if !list.IsArray() {
		list = gjson.ParseBytes(data) // the spec has no envelope here
	}
	if !list.IsArray() {
		return nil
	}
	rows := []any{}
	for _, r := range list.Array() {
		row := form(r)
		if row == nil {
			return nil
		}
		rows = append(rows, row)
	}
	return rows
}

func proxyFileRow(r gjson.Result) map[string]any {
	return copyFields(r, []string{"originalFileUrl", "customPath", "cacheMaxAge"}, nil)
}

func scheduleRow(r gjson.Result) map[string]any {
	row := copyFields(r, []string{"path", "frequencyType"}, []string{"hour", "minute"})
	if row != nil && r.Get("domain").IsObject() {
		// The form takes only the identifier; the answer also has certificates.
		id := r.Get("domain.identifier")
		if id.Type != gjson.String {
			return nil
		}
		row["domain"] = map[string]any{"identifier": id.String()}
	}
	return row
}

// copyFields copies the named fields that are not null; nil when a required one is missing.
func copyFields(r gjson.Result, required, optional []string) map[string]any {
	row := map[string]any{}
	for i, k := range slices.Concat(required, optional) {
		if v := r.Get(k); v.Exists() && v.Type != gjson.Null {
			row[k] = v.Value()
		} else if i < len(required) {
			return nil
		}
	}
	return row
}

// resolveOnOff returns true if --on, false if --off, and errors on neither/both.
func resolveOnOff(on, off bool) (bool, error) {
	switch {
	case on && off:
		return false, fmt.Errorf("--on and --off are mutually exclusive")
	case on:
		return true, nil
	case off:
		return false, nil
	default:
		return false, fmt.Errorf("--on or --off required")
	}
}

func init() {
	powerUpsCmd.AddCommand(powerUpsGetCmd)
	for _, p := range powerUpTypes {
		registerPowerUpToggle(powerUpsCmd, p)
	}
}
