// Package apidocs serves the OpenAPI contract and a browsable page for it. It is meant for staging.
package apidocs

import (
	_ "embed"

	"github.com/gofiber/fiber/v3"
)

// spec is a copy of api/openapi.yaml, written by `npm run build` in api/. A test in api/ fails when the copy is stale.
//
//go:embed openapi.yaml
var spec []byte

const page = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>API documentation</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.17.14/swagger-ui.css" integrity="sha384-wxLW6kwyHktdDGr6Pv1zgm/VGJh99lfUbzSn6HNHBENZlCN7W602k9VkGdxuFvPn" crossorigin="anonymous">
</head>
<body>
<div id="ui"></div>
<script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.17.14/swagger-ui-bundle.js" integrity="sha384-wmyclcVGX/WhUkdkATwhaK1X1JtiNrr2EoYJ+diV3vj4v6OC5yCeSu+yW13SYJep" crossorigin="anonymous"></script>
<script>
SwaggerUIBundle({ url: "openapi.yaml", dom_id: "#ui" });
</script>
</body>
</html>
`

// Spec returns the embedded OpenAPI document.
func Spec() []byte { return spec }

// Mount registers GET /docs and GET /openapi.yaml when enabled. Otherwise it registers nothing, so the
// routes do not exist in production.
func Mount(app *fiber.App, enabled bool) {
	if !enabled {
		return
	}
	app.Get("/openapi.yaml", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "application/yaml; charset=utf-8")
		return c.Send(spec)
	})
	app.Get("/docs", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		return c.SendString(page)
	})
}
