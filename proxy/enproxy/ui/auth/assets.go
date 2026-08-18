package authassets

import (
	"embed"

	"github.com/ccontavalli/enkit/lib/khttp/kassets"
)

//go:embed auth_ui/** index.html
var assets embed.FS

func Data() map[string][]byte {
	return kassets.EmbedFSToMapOrPanic(assets)
}
