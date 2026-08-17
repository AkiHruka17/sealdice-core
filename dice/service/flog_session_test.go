package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFLogPhaseIsDerived(t *testing.T) {
	now := time.Now().UnixMilli()
	session := &FLogSession{IngestExpiresAt: now + 1000}
	if got := phaseOfFLogSession(session, now); got != FLogPhaseActive {
		t.Fatalf("active phase: got %q", got)
	}
	session.IngestExpiresAt = now - 1
	if got := phaseOfFLogSession(session, now); got != FLogPhaseReview {
		t.Fatalf("review phase: got %q", got)
	}
	session.CommittedAt = now
	if got := phaseOfFLogSession(session, now); got != FLogPhaseCommitted {
		t.Fatalf("committed phase: got %q", got)
	}
}

func TestFLogSessionPersistenceRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	if err := InitFLogSessionStore(dataDir); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	session := &FLogSession{
		SessionID: "FLS-test", GroupID: "QQ-Group:1", LogID: 9, LogName: "test",
		OwnerUniformID: "QQ:1", AllowedSubmitters: []string{"QQ:1"}, CreatedAt: now,
		UpdatedAt: now, IngestExpiresAt: now + 60000, Generation: 1, Version: 1,
		Sources: []FLogSource{{Index: 1, OuterRef: HistoricalMessageRef{Platform: "QQ", ID: "100"}, RawPayloads: []FLogRawPayload{{Kind: "onebot.get_msg", Ref: "100", Body: `{"status":"ok"}`}}}},
	}

	fLogSessions.Lock()
	if err := persistFLogSessionLocked(session); err != nil {
		fLogSessions.Unlock()
		t.Fatal(err)
	}
	fLogSessions.byID[session.SessionID] = session
	fLogSessions.byGroupID[session.GroupID] = session.SessionID
	fLogSessions.Unlock()

	path := filepath.Join(dataDir, "flog", "sessions", "FLS-test.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("session file missing: %v", err)
	}

	fLogSessions.Lock()
	fLogSessions.dir = ""
	fLogSessions.byID = map[string]*FLogSession{}
	fLogSessions.byGroupID = map[string]string{}
	fLogSessions.Unlock()
	if err := InitFLogSessionStore(dataDir); err != nil {
		t.Fatal(err)
	}
	view, err := GetFLogSession("FLS-test")
	if err != nil {
		t.Fatal(err)
	}
	if view.GroupID != "QQ-Group:1" || view.Summary.Sources != 1 {
		t.Fatalf("unexpected restored session: %#v", view)
	}
}

func TestHistoricalImportKeyUsesOriginNotRawMsgID(t *testing.T) {
	item := HistoricalLogImportItem{
		RawMsgID: "native-1",
		Origin: HistoricalMessageOrigin{
			SourceGroupID: "123",
			Container:     &HistoricalMessageRef{Platform: "QQ", ID: "outer"},
			NodePath:      []int{1, 2, 3},
		},
	}
	first := HistoricalImportKey("QQ-Group:456", item)
	item.RawMsgID = "another-native-id"
	second := HistoricalImportKey("QQ-Group:456", item)
	if first == "" || first != second {
		t.Fatalf("import key must be stable and independent from RawMsgID: %q != %q", first, second)
	}
	item.Origin.NodePath = []int{1, 2, 4}
	if third := HistoricalImportKey("QQ-Group:456", item); third == first {
		t.Fatal("different origin paths must produce different import keys")
	}
}

func TestNormalizeFLogRoleName(t *testing.T) {
	if got := NormalizeFLogRoleName("调查员 | HP 8 SAN 55"); got != "调查员" {
		t.Fatalf("got %q", got)
	}
}

func TestValidFLogSessionIDRejectsPathTraversal(t *testing.T) {
	for _, value := range []string{"../FLS-test", `FLS-..\evil`, "other"} {
		if validFLogSessionID(value) {
			t.Fatalf("expected invalid session id: %q", value)
		}
	}
	if !validFLogSessionID("FLS-20260817-112000-a1b2c3d4") {
		t.Fatal("generated session id should be valid")
	}
}
