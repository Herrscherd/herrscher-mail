package mail

import (
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestEachOperationDeclaresTheMailboxAndLevelItReaches(t *testing.T) {
	want := map[string]contracts.Access{
		operationLs:         {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationSearch:     {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationRead:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationLabels:     {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationFolders:    {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationMark:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationLabel:      {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationMove:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationSnooze:     {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDraft:      {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDrafts:     {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationDraftRead:  {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationAttach:     {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDetach:     {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDiscard:    {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationCheck:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationSend:       {Resource: resourceMailbox, Level: contracts.LevelSend},
		operationRules:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationRuleSet:    {Resource: resourceMailbox, Level: contracts.LevelAdmin},
		operationRuleRemove: {Resource: resourceMailbox, Level: contracts.LevelAdmin},
		operationRuleTest:   {Resource: resourceMailbox, Level: contracts.LevelRead},
	}
	operations := Connector().Operations()
	if len(operations) != len(want) {
		t.Fatalf("the connector declares %d operations, want %d", len(operations), len(want))
	}
	for _, spec := range operations {
		if got := spec.Access(); got != want[spec.Name] {
			t.Errorf("operation %q declares %+v, want %+v", spec.Name, got, want[spec.Name])
		}
	}
}
