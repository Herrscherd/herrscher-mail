package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	mailboxesSample  = `[{"name":"bravo","kind":"linked","folders":["Projets"],"default":"read","agents":{"agent-a":"write"}},{"name":"alpha","kind":"gmail","default":"none"}]`
	declaredPointers = 6
)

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
	var mailboxes []any
	if err := json.Unmarshal([]byte(mailboxesSample), &mailboxes); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"mail ls": wireRows(t, output.Data), "mail list": mailboxes}
}

func wireRows(t *testing.T, value any) []any {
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
		key := unescape.Replace(segment)
		switch node := value.(type) {
		case map[string]any:
			next, found := node[key]
			if !found {
				return fmt.Errorf("%q: %w", pointer, errPointerUnresolved)
			}
			value = next
		case []any:
			index, isIndex := arrayIndex(key, len(node))
			if !isIndex {
				return fmt.Errorf("%q: %w", pointer, errPointerUnresolved)
			}
			value = node[index]
		default:
			return fmt.Errorf("%q: %w", pointer, errPointerUnresolved)
		}
	}
	return nil
}

func arrayIndex(segment string, length int) (int, bool) {
	if segment != "0" && (segment == "" || segment[0] == '0' || strings.Trim(segment, "0123456789") != "") {
		return 0, false
	}
	index, err := strconv.Atoi(segment)
	return index, err == nil && index < length
}

func checkRef(ref, rows string, emitted map[string]any) error {
	items, isRows := emitted[rows].([]any)
	if !isRows || len(items) == 0 {
		return fmt.Errorf("%q: %w", rows, errNoSample)
	}
	pointer := ref
	if row, isParam := strings.CutPrefix(ref, "$row/"); isParam {
		pointer = "/" + row
	}
	for _, item := range items {
		if err := resolvePointer(item, pointer); err != nil {
			return err
		}
	}
	return nil
}

func wrongRef(ref string) string {
	if strings.HasPrefix(ref, "$row/") {
		return "$row/missing"
	}
	return "/missing"
}

type pointerSite struct {
	name string
	rows string
	ref  string
	set  func(string)
}

func pointerSites(declaration *contracts.UIDeclaration) []pointerSite {
	var sites []pointerSite
	for index := range declaration.Views {
		collectSites(&declaration.Views[index].Root, "", &sites)
	}
	return sites
}

func collectSites(block *contracts.UIBlock, rows string, sites *[]pointerSite) {
	scope := rows
	if block.Bind != nil {
		binding := block.Bind
		verb := strings.Join(binding.Verb, " ")
		for _, param := range slices.Sorted(maps.Keys(binding.Params)) {
			*sites = append(*sites, pointerSite{
				name: verb + " param " + param,
				rows: rows,
				ref:  binding.Params[param],
				set:  func(ref string) { binding.Params[param] = ref },
			})
		}
		scope = verb
	}
	for index := range block.Fields {
		field := &block.Fields[index]
		*sites = append(*sites, pointerSite{
			name: scope + " field " + field.Path,
			rows: scope,
			ref:  field.Path,
			set:  func(ref string) { field.Path = ref },
		})
	}
	for index := range block.Children {
		collectSites(&block.Children[index], scope, sites)
	}
}

func TestEachDeclaredPointerIsCheckedAgainstWhatItsVerbEmits(t *testing.T) {
	emitted := emittedValues(t)
	bundle := mustLoad(t)
	sites := pointerSites(&bundle.Declaration)
	if len(sites) != declaredPointers {
		t.Fatalf("the declaration holds %d pointers, want %d", len(sites), declaredPointers)
	}
	for index, site := range sites {
		t.Run(site.name, func(t *testing.T) {
			if err := checkRef(site.ref, site.rows, emitted); err != nil {
				t.Fatalf("the declared pointer does not resolve: %v", err)
			}
			fresh := mustLoad(t)
			mutant := pointerSites(&fresh.Declaration)[index]
			mutant.set(wrongRef(mutant.ref))
			reread := pointerSites(&fresh.Declaration)[index]
			if err := checkRef(reread.ref, reread.rows, emitted); !errors.Is(err, errPointerUnresolved) {
				t.Fatalf("a wrong key read back as %q got %v, want %v", reread.ref, err, errPointerUnresolved)
			}
		})
	}
}

func TestResolvePointerDescendsIntoArrays(t *testing.T) {
	var rows []any
	if err := json.Unmarshal([]byte(mailboxesSample), &rows); err != nil {
		t.Fatal(err)
	}
	if err := resolvePointer(rows[0], "/folders/0"); err != nil {
		t.Fatalf("/folders/0 does not resolve on the operator entry: %v", err)
	}
	for _, pointer := range []string{"/folders/1", "/folders/00", "/folders/-1", "/folders/x"} {
		if err := resolvePointer(rows[0], pointer); !errors.Is(err, errPointerUnresolved) {
			t.Fatalf("%s got %v, want %v", pointer, err, errPointerUnresolved)
		}
	}
	if err := resolvePointer(rows[1], "/folders/0"); !errors.Is(err, errPointerUnresolved) {
		t.Fatalf("/folders/0 on the minimal entry got %v, want %v", err, errPointerUnresolved)
	}
}
