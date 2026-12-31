package mail

import (
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestEachOperationDeclaresTheMailboxAndLevelItReaches(t *testing.T) {
	want := map[string]contracts.Access{
		operationLs:           {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationSearch:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationRead:         {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationLabels:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationFolders:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationMark:         {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationLabel:        {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationMove:         {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationSnooze:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDraft:        {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDrafts:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationDraftRead:    {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationAttach:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationSlots:        {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDetach:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDiscard:      {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationCheck:        {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationSend:         {Resource: resourceMailbox, Level: contracts.LevelSend},
		operationSchedule:     {Resource: resourceMailbox, Level: contracts.LevelSend},
		operationCancel:       {Resource: resourceMailbox, Level: contracts.LevelSend},
		operationOutbox:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationResolve:      {Resource: resourceMailbox, Level: contracts.LevelAdmin},
		operationRules:        {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationRuleSet:      {Resource: resourceMailbox, Level: contracts.LevelAdmin},
		operationRuleRemove:   {Resource: resourceMailbox, Level: contracts.LevelAdmin},
		operationRuleTest:     {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationAliases:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationFollowup:     {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationFollowups:    {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationThread:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationDigest:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationUntriaged:    {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationTriage:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationToReply:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationDayWrite:     {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDays:         {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationDigestRemove: {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationDigests:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationLink:         {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationUnlink:       {Resource: resourceMailbox, Level: contracts.LevelWrite},
		operationLinks:        {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationCompare:      {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationGroups:       {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationGroup:        {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationWeek:         {Resource: resourceMailbox, Level: contracts.LevelRead},
		operationGroupRemove:  {Resource: resourceMailbox, Level: contracts.LevelAdmin},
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

func TestTheAcceptanceOfAlertsIsKeptForTheOperator(t *testing.T) {
	for _, spec := range Connector().Operations() {
		if spec.Name != operationSend && spec.Name != operationSchedule {
			continue
		}
		var found bool
		for _, param := range spec.Params {
			if param.Name != paramAccept {
				continue
			}
			found = true
			if !param.OperatorOnly {
				t.Errorf("operation %q takes %q from a session, want it kept for the operator", spec.Name, paramAccept)
			}
		}
		if !found {
			t.Errorf("operation %q does not declare %q", spec.Name, paramAccept)
		}
	}
}
