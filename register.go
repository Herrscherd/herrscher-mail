package mail

import contracts "github.com/Herrscherd/herrscher-contracts"

// Kind is the kind of the plugin in herrscher's registry.
const Kind = "gmail"

func init() {
	contracts.Register(pluginDeclaration())
}

func pluginDeclaration() contracts.Plugin {
	return contracts.Plugin{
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
