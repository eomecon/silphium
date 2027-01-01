package events

import (
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// TestListEventsTriageFilterIntegration checks the triage filter and the
// triage_state decoration of the events list against a real database: the
// inbox reads the triage table written by internal/triage.
func TestListEventsTriageFilterIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	for _, table := range []string{"triage", "triage_case"} {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			t.Fatalf("清理 %s: %v", table, err)
		}
	}
	clock := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	mk := func(kind, ext string, at time.Time) Event {
		return Event{
			Source: SourceOf(kind), Kind: kind, ExternalID: ext, Title: "事件 " + ext, Body: "正文",
			SenderName: "张三", SenderID: "open-u1", ConversationName: "张三", ConversationID: "cid-1",
			OccurredAt: at, ReceivedAt: at,
		}
	}
	e1, created, err := st.InsertEvent(ctx, mk(KindIMPrivate, "tri-1", clock))
	if err != nil || !created {
		t.Fatalf("insert e1: %v %v", created, err)
	}
	e2, created, err := st.InsertEvent(ctx, mk(KindMail, "tri-2", clock.Add(time.Minute)))
	if err != nil || !created {
		t.Fatalf("insert e2: %v %v", created, err)
	}

	listIDs := func(triageFilter string) ([]string, ListResult) {
		t.Helper()
		res, err := st.ListEvents(ctx, ListFilter{Triage: triageFilter})
		if err != nil {
			t.Fatalf("ListEvents(triage=%q): %v", triageFilter, err)
		}
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		return ids, res
	}

	// No triage rows yet: everything is "none" with triage_state "none".
	if ids, res := listIDs(TriageNone); len(ids) != 2 {
		t.Fatalf("triage=none ids = %v, want both events", ids)
	} else {
		for _, it := range res.Items {
			if it.TriageState != "none" {
				t.Errorf("triage_state = %q, want none", it.TriageState)
			}
		}
	}
	if ids, _ := listIDs(TriageDeciding); len(ids) != 0 {
		t.Errorf("triage=deciding ids = %v, want none", ids)
	}
	if ids, _ := listIDs(TriageClosed); len(ids) != 0 {
		t.Errorf("triage=closed ids = %v, want none", ids)
	}

	// e1: done + open → deciding.
	qs := []surrealdb.QueryStmt{{SQL: `CREATE triage CONTENT { event_id: $id, event_kind: 'im_private',
		state: 'done', decision: 'open', current: true };`, Vars: map[string]any{"id": e1.ID}}}
	if err := store.QueryRaw(ctx, db, &qs); err != nil {
		t.Fatalf("create triage e1: %v", err)
	}
	if ids, res := listIDs(TriageDeciding); len(ids) != 1 || ids[0] != e1.ID || res.Items[0].TriageState != "deciding" {
		t.Fatalf("deciding: ids=%v state=%q", ids, firstState(res))
	}
	if ids, _ := listIDs(TriageNone); len(ids) != 1 || ids[0] != e2.ID {
		t.Errorf("none with e1 deciding: ids=%v", ids)
	}
	if res, err := st.GetEvent(ctx, e1.ID); err != nil || res.TriageState != "deciding" {
		t.Errorf("GetEvent triage_state = %q %v", res.TriageState, err)
	}

	// e1 adopted → closed; e2 running → still "none" (未研判或研判失败 / 研判中) with state running.
	qs = []surrealdb.QueryStmt{
		{SQL: `UPDATE triage SET decision = 'adopted' WHERE event_id = $id1;`, Vars: map[string]any{"id1": e1.ID}},
		{SQL: `CREATE triage CONTENT { event_id: $id2, event_kind: 'mail', state: 'running', current: true };`, Vars: map[string]any{"id2": e2.ID}},
	}
	if err := store.QueryRaw(ctx, db, &qs); err != nil {
		t.Fatalf("update triage: %v", err)
	}
	if ids, res := listIDs(TriageClosed); len(ids) != 1 || ids[0] != e1.ID || res.Items[0].TriageState != "closed" {
		t.Fatalf("closed: ids=%v", ids)
	}
	if ids, res := listIDs(TriageNone); len(ids) != 1 || ids[0] != e2.ID || res.Items[0].TriageState != "running" {
		t.Fatalf("none with e2 running: ids=%v state=%q", ids, firstState(res))
	}
	if ids, _ := listIDs(TriageAll); len(ids) != 2 {
		t.Errorf("no triage filter: ids=%v, want both", ids)
	}

	// e2 failed → "none" filter still matches, badge failed.
	qs = []surrealdb.QueryStmt{{SQL: `UPDATE triage SET state = 'failed', error = '模型超时' WHERE event_id = $id;`, Vars: map[string]any{"id": e2.ID}}}
	if err := store.QueryRaw(ctx, db, &qs); err != nil {
		t.Fatalf("fail triage e2: %v", err)
	}
	if ids, res := listIDs(TriageNone); len(ids) != 1 || ids[0] != e2.ID || res.Items[0].TriageState != "failed" {
		t.Fatalf("none with e2 failed: ids=%v state=%q", ids, firstState(res))
	}

	// Invalid filter is refused.
	if _, err := st.ListEvents(ctx, ListFilter{Triage: "bogus"}); err == nil {
		t.Errorf("invalid triage filter should fail")
	}
}

func firstState(res ListResult) string {
	if len(res.Items) == 0 {
		return ""
	}
	return res.Items[0].TriageState
}
