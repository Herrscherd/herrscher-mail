package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const mailboxesSample = `[{"name":"work","kind":"gmail"}]`

var (
	errPointerUnresolved = errors.New("ui pointer resolves in no value the verb emits")
	errNoSample          = errors.New("ui binding has no emitted value to check its pointers against")
)

func emittedValues(t *testing.T) map[string]any {
	t.Helper()
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	messages := wireValue(t, output.Data)
	var mailboxes []any
	if err := json.Unmarshal([]byte(mailboxesSample), &mailboxes); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"mail ls": messages, "mail list": mailboxes}
}

func wireValue(t *testing.T, value any) []any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var rows []any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func resolvePointer(value any, pointer string) error {
	unescape := strings.NewReplacer("~1", "/", "~0", "~")
	for _, segment := range strings.Split(pointer[1:], "/") {
		object, isObject := value.(map[string]any)
		if !isObject {
			return fmt.Errorf("%q: %w", pointer, errPointerUnresolved)
		}
		next, found := object[unescape.Replace(segment)]
		if !found {
			return fmt.Errorf("%q: %w", pointer, errPointerUnresolved)
		}
		value = next
	}
	return nil
}

func checkParam(ref string, row any) error {
	pointer, isRow := strings.CutPrefix(ref, "$row/")
	if !isRow {
		return nil
	}
	return resolvePointer(row, "/"+pointer)
}

func checkBlock(block *contracts.UIBlock, row any, emitted map[string]any) error {
	if block.Bind == nil {
		return checkScope(block, row, emitted)
	}
	for name, ref := range block.Bind.Params {
		if err := checkParam(ref, row); err != nil {
			return fmt.Errorf("param %q: %w", name, err)
		}
	}
	verb := strings.Join(block.Bind.Verb, " ")
	rows, isRows := emitted[verb].([]any)
	if !isRows || len(rows) == 0 {
		return fmt.Errorf("%q: %w", verb, errNoSample)
	}
	for _, item := range rows {
		if err := checkScope(block, item, emitted); err != nil {
			return err
		}
	}
	return nil
}

func checkScope(block *contracts.UIBlock, row any, emitted map[string]any) error {
	for _, field := range block.Fields {
		if err := resolvePointer(row, field.Path); err != nil {
			return fmt.Errorf("field %q: %w", field.Path, err)
		}
	}
	for index := range block.Children {
		if err := checkBlock(&block.Children[index], row, emitted); err != nil {
			return err
		}
	}
	return nil
}

func checkPointers(bundle contracts.UIBundle, emitted map[string]any) error {
	for index := range bundle.Declaration.Views {
		view := &bundle.Declaration.Views[index]
		if err := checkBlock(&view.Root, nil, emitted); err != nil {
			return fmt.Errorf("view %s: %w", view.ID, err)
		}
	}
	return nil
}

func TestTheDeclaredPointersResolveInWhatTheVerbsEmit(t *testing.T) {
	bundle, err := loadInterface(pluginDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPointers(bundle, emittedValues(t)); err != nil {
		t.Fatal(err)
	}
}

func TestTheDeclaredPointersRefuseAWrongKey(t *testing.T) {
	cases := []struct {
		name string
		from string
		to   string
	}{
		{name: "sender column reads a key the verb does not emit", from: `"path": "/from"`, to: `"path": "/sender"`},
		{name: "subject column reads the key in the wrong case", from: `"path": "/subject"`, to: `"path": "/Subject"`},
		{name: "date column reads another key", from: `"path": "/date"`, to: `"path": "/received"`},
		{name: "mailbox param reads the listing in the wrong case", from: `"$row/name"`, to: `"$row/Name"`},
		{name: "mailbox kind read under another key", from: `"path": "/kind"`, to: `"path": "/Kind"`},
	}
	emitted := emittedValues(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := pluginDeclaration()
			plugin.UI = mutatedUI(t, tc.from, tc.to)
			bundle, err := loadInterface(plugin)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkPointers(bundle, emitted); !errors.Is(err, errPointerUnresolved) {
				t.Fatalf("got %v, want %v", err, errPointerUnresolved)
			}
		})
	}
}
