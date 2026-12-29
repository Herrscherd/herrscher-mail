package mail

import (
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

// Kind is the kind of the plugin in herrscher's registry.
const Kind = "gmail"

func init() {
	plugin.Register(pluginDeclaration())
}

func pluginDeclaration() plugin.Plugin {
	return plugin.Plugin{
		Manifest: contracts.Manifest{
			Kind:     Kind,
			Category: contracts.CategoryConnector,
			Status:   contracts.StatusLive,
		},
		Connector: Connector(),
		Catalog:   localeRoot{},
		UI:        uiRoot{},
	}
}
