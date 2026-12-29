package mail

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/plugin"
	"github.com/Herrscherd/herrscher-contracts/ui"
)

const mailboxRefreshSeconds = 300

func declaredVerbs() []contracts.UIVerb {
	declared := pluginDeclaration()
	family := declared.Connector.Family()
	owner := declared.Manifest.Kind
	verbs := []contracts.UIVerb{{Path: []string{family, "list"}, Owner: owner, ReadOnly: true}}
	for _, spec := range declared.Connector.Operations() {
		verbs = append(verbs, contracts.UIVerb{Path: []string{family, spec.Name}, Owner: owner, ReadOnly: spec.Effect == contracts.EffectRead})
	}
	return verbs
}

func loadInterface(declared plugin.Plugin) (ui.Bundle, error) {
	bundle, err := plugin.LoadUI(&declared)
	if err != nil {
		return ui.Bundle{}, err
	}
	if err := bundle.CheckVerbs(declaredVerbs()); err != nil {
		return ui.Bundle{}, err
	}
	return bundle, nil
}

func mustLoad(t *testing.T) ui.Bundle {
	t.Helper()
	bundle, err := loadInterface(pluginDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func mutatedUI(t *testing.T, mutate func(*ui.Declaration)) fs.FS {
	t.Helper()
	data, err := fs.ReadFile(uiRoot{}, ui.DeclarationFile)
	if err != nil {
		t.Fatal(err)
	}
	var declaration ui.Declaration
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
		if name == ui.DeclarationFile {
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

func declaredBindings(declaration *ui.Declaration) []*ui.Binding {
	var found []*ui.Binding
	for index := range declaration.Views {
		collectBindings(&declaration.Views[index].Root, &found)
	}
	return found
}

func collectBindings(block *ui.Block, found *[]*ui.Binding) {
	if block.Bind != nil {
		*found = append(*found, block.Bind)
	}
	for index := range block.Children {
		collectBindings(&block.Children[index], found)
	}
}

func bindingOf(declaration *ui.Declaration, verb string) *ui.Binding {
	for _, binding := range declaredBindings(declaration) {
		if slices.Equal(binding.Verb, []string{"mail", verb}) {
			return binding
		}
	}
	return nil
}

func TestTheInterfaceLoadsAndItsVerbsAreDeclared(t *testing.T) {
	declared := pluginDeclaration()
	if err := plugin.ValidateUI(&declared); err != nil {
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
		mutate func(*ui.Declaration)
		want   error
	}{
		{
			name:   "a text key the catalog lacks",
			mutate: func(d *ui.Declaration) { d.Rail[0].Label = "mail.ui.rail.missing" },
			want:   ui.ErrText,
		},
		{
			name:   "a binding reads the draft verb, which writes",
			mutate: func(d *ui.Declaration) { bindingOf(d, "ls").Verb = []string{"mail", "draft"} },
			want:   ui.ErrWrite,
		},
		{
			name:   "a binding reads the send verb, which sends",
			mutate: func(d *ui.Declaration) { bindingOf(d, "ls").Verb = []string{"mail", "send"} },
			want:   ui.ErrWrite,
		},
		{
			name:   "a binding reads a verb mail does not have",
			mutate: func(d *ui.Declaration) { bindingOf(d, "ls").Verb = []string{"mail", "nope"} },
			want:   ui.ErrVerb,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			declared := pluginDeclaration()
			declared.UI = mutatedUI(t, tc.mutate)
			if _, err := loadInterface(declared); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
