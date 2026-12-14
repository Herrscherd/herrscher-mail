package mail

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const mailboxRefreshSeconds = 300

func declaredVerbs() []contracts.UIVerb {
	plugin := pluginDeclaration()
	family := plugin.Connector.Family()
	owner := plugin.Manifest.Kind
	verbs := []contracts.UIVerb{{Path: []string{family, "list"}, Owner: owner, ReadOnly: true}}
	for _, spec := range plugin.Connector.Operations() {
		verbs = append(verbs, contracts.UIVerb{Path: []string{family, spec.Name}, Owner: owner, ReadOnly: spec.Effect == contracts.EffectRead})
	}
	return verbs
}

func loadInterface(plugin contracts.Plugin) (contracts.UIBundle, error) {
	bundle, err := contracts.LoadUI(&plugin)
	if err != nil {
		return contracts.UIBundle{}, err
	}
	if err := bundle.CheckVerbs(declaredVerbs()); err != nil {
		return contracts.UIBundle{}, err
	}
	return bundle, nil
}

func mustLoad(t *testing.T) contracts.UIBundle {
	t.Helper()
	bundle, err := loadInterface(pluginDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func mutatedUI(t *testing.T, mutate func(*contracts.UIDeclaration)) fs.FS {
	t.Helper()
	data, err := fs.ReadFile(uiRoot{}, contracts.UIDeclarationFile)
	if err != nil {
		t.Fatal(err)
	}
	var declaration contracts.UIDeclaration
	if err = json.Unmarshal(data, &declaration); err != nil {
		t.Fatal(err)
	}
	mutate(&declaration)
	mutated, err := json.Marshal(declaration)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	err = fs.WalkDir(uiRoot{}, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(uiRoot{}, name)
		if err != nil {
			return err
		}
		if name == contracts.UIDeclarationFile {
			data = mutated
		}
		files[name] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func declaredBindings(declaration *contracts.UIDeclaration) []*contracts.UIBinding {
	var found []*contracts.UIBinding
	for index := range declaration.Views {
		collectBindings(&declaration.Views[index].Root, &found)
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

func bindingOf(declaration *contracts.UIDeclaration, verb string) *contracts.UIBinding {
	for _, binding := range declaredBindings(declaration) {
		if slices.Equal(binding.Verb, []string{"mail", verb}) {
			return binding
		}
	}
	return nil
}

func TestTheInterfaceLoadsAndItsVerbsAreDeclared(t *testing.T) {
	plugin := pluginDeclaration()
	if err := contracts.ValidateUI(&plugin); err != nil {
		t.Fatal(err)
	}
	mustLoad(t)
}

func TestTheMailboxesAndTheirMessagesRefreshEveryFiveMinutes(t *testing.T) {
	bundle := mustLoad(t)
	bindings := declaredBindings(&bundle.Declaration)
	if len(bindings) != 2 {
		t.Fatalf("the view has %d bindings, want 2: mail list and mail ls", len(bindings))
	}
	for _, binding := range bindings {
		if binding.Refresh.EverySeconds != mailboxRefreshSeconds {
			t.Errorf("%v refreshes every %d seconds, want %d", binding.Verb, binding.Refresh.EverySeconds, mailboxRefreshSeconds)
		}
	}
}

func TestTheInterfaceRefusesWhatThisConnectorDoesNotDeclare(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*contracts.UIDeclaration)
		want   error
	}{
		{
			name:   "a text key the catalog lacks",
			mutate: func(d *contracts.UIDeclaration) { d.Rail[0].Label = "mail.ui.rail.missing" },
			want:   contracts.ErrUIText,
		},
		{
			name:   "a binding reads the draft verb, which writes",
			mutate: func(d *contracts.UIDeclaration) { bindingOf(d, "ls").Verb = []string{"mail", "draft"} },
			want:   contracts.ErrUIWrite,
		},
		{
			name:   "a binding reads the send verb, which sends",
			mutate: func(d *contracts.UIDeclaration) { bindingOf(d, "ls").Verb = []string{"mail", "send"} },
			want:   contracts.ErrUIWrite,
		},
		{
			name:   "a binding reads a verb mail does not have",
			mutate: func(d *contracts.UIDeclaration) { bindingOf(d, "ls").Verb = []string{"mail", "nope"} },
			want:   contracts.ErrUIVerb,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := pluginDeclaration()
			plugin.UI = mutatedUI(t, tc.mutate)
			if _, err := loadInterface(plugin); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
