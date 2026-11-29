package business

import (
	"encoding/json"
	"regexp"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
)

// Search request keys become SQL. frame's column check only validates the
// first word of a key ("id <> '' OR id" passes as "id"), so every key is
// matched here against an exact allow-list and rebuilt from constants;
// caller text only ever travels as a bind parameter.

// notificationFilterColumns are the notifications columns SearchRequest.extras
// may filter on by equality.
var notificationFilterColumns = map[string]struct{}{
	"id": {}, "parent_id": {}, "partition_id": {},
	"sender_profile_id": {}, "sender_profile_type": {}, "sender_contact_id": {},
	"recipient_profile_id": {}, "recipient_profile_type": {}, "recipient_contact_id": {},
	"route_id": {}, "out_bound": {}, "language_id": {}, "template_id": {},
	"notification_type": {}, "transient_id": {}, "external_id": {}, "status_id": {},
	"state": {}, "priority": {},
}

// notificationTextColumns are the text columns SearchRequest.properties may
// name: each one matches the query by equality, OR'd with the full-text match.
var notificationTextColumns = map[string]struct{}{
	"id": {}, "parent_id": {}, "sender_contact_id": {}, "recipient_contact_id": {},
	"route_id": {}, "language_id": {}, "template_id": {}, "notification_type": {},
	"transient_id": {}, "external_id": {}, "status_id": {},
}

// payloadKeyPrefix selects a top-level payload key: "payload.campaign".
const payloadKeyPrefix = "payload."

var payloadKeyRE = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)

// payloadFilterClause is the AND filter for payload keys.
const payloadFilterClause = "payload @> ?::jsonb"

const searchableClause = "searchable @@ websearch_to_tsquery('english', ?)"

// notificationSearchFilters returns the AND filters (extras, id_query) and
// OR filters (full-text query plus properties) for a notification search.
// Any key outside the allow-lists is an InvalidArgument error.
func notificationSearchFilters(req *commonv1.SearchRequest) (and, or map[string]any, err error) {
	and = map[string]any{}
	payload := map[string]any{}

	for key, val := range req.GetExtras().AsMap() {
		if !isScalar(val) {
			return nil, nil, connect.Errorf(connect.CodeInvalidArgument,
				"search extras %q: value must be a string, number or boolean", key)
		}
		if name, ok := strings.CutPrefix(key, payloadKeyPrefix); ok {
			if !payloadKeyRE.MatchString(name) {
				return nil, nil, connect.Errorf(connect.CodeInvalidArgument,
					"search extras %q: payload key must be 1-64 letters, digits, '_' or '-'", key)
			}
			payload[name] = val
			continue
		}
		if _, ok := notificationFilterColumns[key]; !ok {
			return nil, nil, connect.Errorf(connect.CodeInvalidArgument, "search extras %q: not a filterable field", key)
		}
		and[key+" = ?"] = val
	}
	if len(payload) > 0 {
		// One parameterised containment match for all payload keys.
		doc, mErr := json.Marshal(payload)
		if mErr != nil {
			return nil, nil, connect.Errorf(connect.CodeInvalidArgument, "search extras: payload filter: %v", mErr)
		}
		and[payloadFilterClause] = string(doc)
	}
	if id := req.GetIdQuery(); id != "" {
		and["id = ?"] = id
	}

	q := req.GetQuery()
	if q == "" {
		return and, nil, nil
	}
	or = map[string]any{searchableClause: q}
	for _, prop := range req.GetProperties() {
		if _, ok := notificationTextColumns[prop]; !ok {
			return nil, nil, connect.Errorf(connect.CodeInvalidArgument, "search properties %q: not a searchable field", prop)
		}
		or[prop+" = ?"] = q
	}
	return and, or, nil
}

func isScalar(v any) bool {
	switch v.(type) {
	case string, float64, bool:
		return true
	default:
		return false
	}
}
