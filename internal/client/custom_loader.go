package client

import (
	"context"
	"net/url"
)

// GenerateCustomLoader — POST /api/v2/container/{id}/custom-loader.
//
// IMPORTANT: this is the ONE endpoint where Stape uses singular `container`
// in the path (everything else is plural `containers`).
//
// Body satisfies ContainerCustomLoaderDTO. The spec requires every field; all but
// dataLayerObjectName may be null:
//
//	webGtmId, domain, source (enum), dataLayerObjectName,
//	userIdentifierType (enum), userIdentifierValue, sameOriginPath
func (c *Client) GenerateCustomLoader(ctx context.Context, container string, body any) ([]byte, error) {
	return c.PostRead(ctx, "/api/v2/container/"+url.PathEscape(container)+"/custom-loader", body)
}
