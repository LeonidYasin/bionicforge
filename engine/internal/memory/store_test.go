package memory

import (
	"testing"
)

func TestHybridKnowledgeSearchAndSessionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddKnowledge("lesson", "Phenom II No-AVX rule", "Always pin numpy==2.2.6 and avoid pyarrow on Phenom II X6", "bionicforge"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddKnowledge("fact", "PC Router Port", "Home PC llama.cpp and PolyStrata run on 192.168.0.50:8080", "bionicforge"); err != nil {
		t.Fatal(err)
	}

	hits := st.SearchKnowledge("пины numpy без AVX на Phenom", 2)
	if len(hits) == 0 || hits[0].Item.Title != "Phenom II No-AVX rule" {
		t.Fatalf("unexpected search hits: %+v", hits)
	}

	sess := Session{
		ID:        "ses_1",
		Title:     "Test Session",
		Workspace: "/tmp/ws",
		Model:     "pc/inkling",
		Messages:  []Message{{Role: "user", Content: "Привет"}},
	}
	if err := st.SaveSession(sess); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadSession("ses_1")
	if err != nil || loaded.Title != "Test Session" || len(loaded.Messages) != 1 {
		t.Fatalf("failed round-trip load: %v %+v", err, loaded)
	}
}
