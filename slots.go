package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-calendar/calendarapi"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	settingCalendar  = "calendar"
	operationSlots   = "slots"
	paramWindowFrom  = "from"
	paramWindowTo    = "to"
	paramZone        = "zone"
	paramMinutes     = "minutes"
	textDays         = "Days"
	defaultSlotLimit = 5
	defaultSlotZone  = "UTC"
	maxSlotMinutes   = 24 * 60
	hoursPerDay      = 24
	slotWindowDays   = int(calendarapi.MaxFreeSlotWindow / (hoursPerDay * time.Hour))
	occupationLength = time.Minute
	slotDateLayout   = "2006-01-02"
	slotTimeLayout   = "15:04"
)

type slotRequest struct {
	from     time.Time
	to       time.Time
	zone     *time.Location
	zoneName string
	minutes  time.Duration
	limit    int
}

type slotsOutcome struct {
	Draft    mailbox.Draft `json:"draft"`
	Added    []string      `json:"added"`
	Partial  bool          `json:"partial"`
	SyncedAt *time.Time    `json:"synced_at,omitempty"`
}

func declaredCalendar(settings contracts.PluginConfig) ([]contracts.ConnectorName, error) {
	name, err := parseCalendar(settings.Get(settingCalendar))
	if err != nil {
		return nil, err
	}
	if name.IsZero() {
		return nil, nil
	}
	return []contracts.ConnectorName{name}, nil
}

func parseCalendar(raw string) (contracts.ConnectorName, error) {
	if raw == "" {
		return contracts.ConnectorName{}, nil
	}
	name, err := contracts.ParseConnectorName(raw)
	if err != nil {
		return contracts.ConnectorName{}, ErrBadCalendar
	}
	return name, nil
}

func (a *account) slotFinder(ctx context.Context) (calendarapi.FreeSlotFinder, error) {
	if a.calendar.IsZero() {
		return nil, ErrCalendarUndeclared
	}
	if a.peers == nil {
		return nil, ErrCalendarAbsent
	}
	peer, err := a.peers.Peer(ctx, a.calendar)
	if err != nil {
		return nil, peerFailure(err)
	}
	finder, ok := peer.(calendarapi.FreeSlotFinder)
	if !ok {
		return nil, ErrCalendarNotOffered
	}
	return finder, nil
}

func peerFailure(err error) error {
	switch {
	case isCancellation(err):
		return err
	case errors.Is(err, connector.ErrPeerAbsent):
		return ErrCalendarAbsent
	case errors.Is(err, connector.ErrPeerNotOffered):
		return ErrCalendarNotOffered
	case errors.Is(err, connector.ErrPeerNotPermitted):
		return ErrCalendarNotPermitted
	case errors.Is(err, connector.ErrSecretMissing):
		return ErrCalendarAccess
	default:
		return ErrCalendarUnavailable
	}
}

func calendarFailure(err error) error {
	switch {
	case isCancellation(err):
		return err
	case errors.Is(err, calendarapi.ErrFreeSlotAccess), errors.Is(err, connector.ErrSecretMissing):
		return ErrCalendarAccess
	default:
		return ErrCalendarUnavailable
	}
}

func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func readSlotRequest(call connector.OperationCall) (slotRequest, error) {
	from, err := slotTime(call, paramWindowFrom)
	if err != nil {
		return slotRequest{}, err
	}
	until, err := slotTime(call, paramWindowTo)
	if err != nil {
		return slotRequest{}, err
	}
	if !until.After(from) {
		return slotRequest{}, badParamError{name: paramWindowTo}
	}
	if until.Sub(from) > calendarapi.MaxFreeSlotWindow {
		return slotRequest{}, ErrSlotWindowLong
	}
	zoneName := valueOf(call, paramZone)
	if zoneName == "" {
		zoneName = defaultSlotZone
	}
	zone, err := time.LoadLocation(zoneName)
	if err != nil {
		return slotRequest{}, badParamError{name: paramZone}
	}
	minutes, err := slotMinutes(call)
	if err != nil {
		return slotRequest{}, err
	}
	limit, err := slotLimit(call)
	if err != nil {
		return slotRequest{}, err
	}
	return slotRequest{from: from, to: until, zone: zone, zoneName: zoneName, minutes: minutes, limit: limit}, nil
}

func slotTime(call connector.OperationCall, name string) (time.Time, error) {
	value, given := call.Value(name)
	if !given {
		return time.Time{}, badParamError{name: name}
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, badParamError{name: name}
	}
	return parsed, nil
}

func slotMinutes(call connector.OperationCall) (time.Duration, error) {
	minutes, err := strconv.Atoi(valueOf(call, paramMinutes))
	if err != nil || minutes < 1 || minutes > maxSlotMinutes {
		return 0, badParamError{name: paramMinutes}
	}
	return time.Duration(minutes) * time.Minute, nil
}

func slotLimit(call connector.OperationCall) (int, error) {
	raw := valueOf(call, paramLimit)
	if raw == "" {
		return defaultSlotLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 {
		return 0, badParamError{name: paramLimit}
	}
	return min(limit, calendarapi.MaxFreeSlots), nil
}

func (r slotRequest) query(occupations []connector.Occupation) calendarapi.FreeSlotQuery {
	return calendarapi.FreeSlotQuery{
		From:    r.from.In(r.zone),
		To:      r.to.In(r.zone),
		Minimum: r.minutes,
		Busy:    busyPeriods(occupations),
		Limit:   r.limit,
	}
}

func busyPeriods(occupations []connector.Occupation) []calendarapi.Period {
	busy := make([]calendarapi.Period, 0, len(occupations))
	for _, occupation := range occupations {
		busy = append(busy, calendarapi.Period{Start: occupation.Start, End: occupation.Start.Add(occupationLength)})
	}
	return busy
}

func slotLines(periods []calendarapi.Period, zone *time.Location, zoneName string) []string {
	lines := make([]string, 0, len(periods))
	for _, period := range periods {
		lines = append(lines, slotLine(period, zone, zoneName))
	}
	return lines
}

func slotLine(period calendarapi.Period, zone *time.Location, zoneName string) string {
	start, end := period.Start.In(zone), period.End.In(zone)
	if start.Format(slotDateLayout) == end.Format(slotDateLayout) {
		return fmt.Sprintf("- %s %s → %s (%s)", start.Format(slotDateLayout), start.Format(slotTimeLayout), end.Format(slotTimeLayout), zoneName)
	}
	return fmt.Sprintf("- %s %s → %s %s (%s)", start.Format(slotDateLayout), start.Format(slotTimeLayout), end.Format(slotDateLayout), end.Format(slotTimeLayout), zoneName)
}

func withSlotLines(body string, lines []string) string {
	block := strings.Join(lines, "\n")
	switch {
	case body == "":
		return block
	case strings.HasSuffix(body, "\n\n"):
		return body + block
	case strings.HasSuffix(body, "\n"):
		return body + "\n" + block
	default:
		return body + "\n\n" + block
	}
}

func syncedAt(when time.Time) *time.Time {
	if when.IsZero() {
		return nil
	}
	return &when
}

func slots(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	if err := box.drafting().checkSlotTarget(identifier); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	request, err := readSlotRequest(call)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	if call.OccupationsCapped {
		return connector.OperationOutput{}, unsent(ErrOccupationsCapped)
	}
	finder, err := box.slotFinder(ctx)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	found, err := finder.FindFreeSlots(ctx, request.query(call.Occupations))
	if err != nil {
		return connector.OperationOutput{}, unsent(calendarFailure(err))
	}
	lines := slotLines(found.Slots, request.zone, request.zoneName)
	draft, err := box.drafting().appendSlots(identifier, lines)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	return connector.OperationOutput{Data: slotsOutcome{Draft: draft, Added: lines, Partial: found.Partial, SyncedAt: syncedAt(found.SyncedAt)}}, nil
}

func (d *drafting) checkSlotTarget(identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return ErrNoDraft
	}
	if err := d.returns(identifier); err != nil {
		return err
	}
	_, err := d.editableDraft(d.store(), identifier)
	return err
}

func (d *drafting) appendSlots(identifier string, lines []string) (mailbox.Draft, error) {
	var result mailbox.Draft
	err := d.guard.mutate([]string{identifier}, func() error {
		store := d.store()
		draft, err := d.editableDraft(store, identifier)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			result = draft
			return nil
		}
		draft.Body = withSlotLines(draft.Body, lines)
		store.SweepAttachments(identifier, draft)
		draft, err = d.applyDraftFields(draft, draftEdit{})
		if err != nil {
			return err
		}
		if err := store.SaveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func slotsText(view connector.TextView) (string, error) {
	var outcome slotsOutcome
	if err := json.Unmarshal(view.Data, &outcome); err != nil {
		return "", err
	}
	var lines []string
	if len(outcome.Added) == 0 {
		lines = append(lines, view.Text("mail.slots.none", nil))
	} else {
		lines = append(lines, view.Text("mail.slots.added", nil))
		lines = append(lines, outcome.Added...)
	}
	if outcome.SyncedAt != nil {
		lines = append(lines, view.Text("mail.slots.synced", map[string]any{textValue: outcome.SyncedAt.Format(time.RFC3339)}))
	}
	if outcome.Partial {
		lines = append(lines, view.Text("mail.slots.partial", nil))
	}
	return strings.Join(lines, "\n"), nil
}

func slotOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationSlots, Help: "mail.op.slots", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
			{Name: paramWindowFrom, Help: "mail.param.slot_from", Role: connector.ParamValue, Required: true},
			{Name: paramWindowTo, Help: "mail.param.slot_to", Role: connector.ParamValue, Required: true},
			{Name: paramZone, Help: "mail.param.slot_zone", Role: connector.ParamValue},
			{Name: paramMinutes, Help: "mail.param.minutes", Role: connector.ParamValue, Required: true},
			{Name: paramLimit, Help: "mail.param.slot_limit", Role: connector.ParamValue},
		},
		Occupations:  &connector.OccupationWindow{From: paramWindowFrom, To: paramWindowTo},
		MaxDataBytes: listDataBytes,
	}, slots).WithText(slotsText)
}
