package mail

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const mailboxRefreshSeconds = 300

func declaredVerbs() []contracts.Cmd {
	plugin := pluginDeclaration()
	family := plugin.Connector.Family()
	verbs := []contracts.Cmd{{Path: []string{family, "list"}, ReadOnly: true}}
	for _, spec := range plugin.Connector.Operations() {
		verbs = append(verbs, contracts.Cmd{Path: []string{family, spec.Name}, ReadOnly: spec.Effect == contracts.EffectRead})
	}
	return verbs
}

func loadInterface(plugin contracts.Plugin) (contracts.UIBundle, error) {
	bundle, err := contracts.LoadUI(&plugin)
	if err != nil {
		return contracts.UIBundle{}, err
	}
	if err := bundle.CheckVerbs(declaredVerbs(), nil); err != nil {
		return contracts.UIBundle{}, err
	}
	return bundle, nil
}

func mutatedUI(t *testing.T, from, to string) fs.FS {
	t.Helper()
	files := fstest.MapFS{}
	err := fs.WalkDir(uiRoot{}, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(uiRoot{}, name)
		if err != nil {
			return err
		}
		if name == contracts.UIDeclarationFile {
			text := string(data)
			if !strings.Contains(text, from) {
				t.Fatalf("ui.json holds no %q to mutate", from)
			}
			data = []byte(strings.Replace(text, from, to, 1))
		}
		files[name] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func viewBindings(bundle contracts.UIBundle) []*contracts.UIBinding {
	var found []*contracts.UIBinding
	for index := range bundle.Declaration.Views {
		collectBindings(&bundle.Declaration.Views[index].Root, &found)
	}
	return found
}

func collectBindings(block *contracts.UIBlock, found *[]*contracts.UIBinding) {
	if block.Bind != nil {
		*found = append(*found, block.Bind)
	}
	for index := range block.Children {
		collectBindings(&block.Children[index], found)
	}
}

func TestTheInterfaceLoadsAndItsVerbsAreDeclared(t *testing.T) {
	plugin := pluginDeclaration()
	if err := contracts.ValidateUI(&plugin); err != nil {
		t.Fatal(err)
	}
	if _, err := loadInterface(plugin); err != nil {
		t.Fatal(err)
	}
}

func TestTheMailboxesAndTheirMessagesRefreshEveryFiveMinutes(t *testing.T) {
	bundle, err := loadInterface(pluginDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	bindings := viewBindings(bundle)
	if len(bindings) != 2 {
		t.Fatalf("the view has %d bindings, want 2: mail list and mail ls", len(bindings))
	}
	for _, binding := range bindings {
		if binding.Refresh.EverySeconds != mailboxRefreshSeconds {
			t.Errorf("%v refreshes every %d seconds, want %d", binding.Verb, binding.Refresh.EverySeconds, mailboxRefreshSeconds)
		}
	}
}

func TestTheInterfaceRefusesABrokenDeclaration(t *testing.T) {
	cases := []struct {
		name string
		from string
		to   string
		want error
	}{
		{name: "invalid ui.json", from: "{", to: "{{", want: contracts.ErrUIDeclaration},
		{name: "unknown text key", from: `"mail.ui.rail.mail"`, to: `"mail.ui.rail.missing"`, want: contracts.ErrUIText},
		{name: "view not declared", from: `"opens": "gmail.mailboxes"`, to: `"opens": "gmail.nope"`, want: contracts.ErrUIOpens},
		{name: "binding reads an undeclared verb", from: `"ls"]`, to: `"nope"]`, want: contracts.ErrUIVerb},
		{name: "binding reads a writing verb", from: `"ls"]`, to: `"draft"]`, want: contracts.ErrUIWrite},
		{name: "binding reads a sending verb", from: `"ls"]`, to: `"send"]`, want: contracts.ErrUIWrite},
		{name: "binding refreshes too often", from: `"everySeconds": 300`, to: `"everySeconds": 1`, want: contracts.ErrUIBinding},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := pluginDeclaration()
			plugin.UI = mutatedUI(t, tc.from, tc.to)
			if _, err := loadInterface(plugin); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
