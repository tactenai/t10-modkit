package ontology_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/tactenai/t10-modkit/ontology"
)

// mergedFixture holds the Go merge of a tenant layer into its core and
// web/ontology.ts's equal: testdata/merged/fixture.json is a descriptor with a
// tenant layer and, per type and action, what the merge answers. This test
// records it with ONTOLOGY_RECORD=1; agentDescription's test and
// testdata/merged/merge.test.ts check against it.
const mergedFixture = "testdata/merged/fixture.json"

type merged struct {
	Descriptor ontology.Descriptor `json:"descriptor"`
	Types      map[string]struct {
		Properties  map[string]ontology.Property     `json:"properties"`
		Transitions map[string][]ontology.Transition `json:"transitions"`
	} `json:"types"`
	Params map[string]map[string]ontology.Param `json:"params"`
}

func TestMergedFixture(t *testing.T) {
	w := newWorld(t)
	var d ontology.Descriptor
	if err := json.Unmarshal([]byte(w.call("GET", "/v1/ontology", w.as(w.rep), nil).raw), &d); err != nil {
		t.Fatal(err)
	}
	var want merged
	want.Descriptor = d
	want.Types = map[string]struct {
		Properties  map[string]ontology.Property     `json:"properties"`
		Transitions map[string][]ontology.Transition `json:"transitions"`
	}{}
	for name := range d.ObjectTypes {
		want.Types[name] = struct {
			Properties  map[string]ontology.Property     `json:"properties"`
			Transitions map[string][]ontology.Transition `json:"transitions"`
		}{d.Properties(name), d.Transitions(name)}
	}
	want.Params = map[string]map[string]ontology.Param{}
	for name := range d.ActionTypes {
		want.Params[name] = d.Params(name)
	}
	got, _ := json.MarshalIndent(want, "", "  ")
	if os.Getenv("ONTOLOGY_RECORD") != "" {
		if err := os.MkdirAll("testdata/merged", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mergedFixture, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(mergedFixture)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(got)+"\n" {
		t.Fatalf("%s is stale: record it again with ONTOLOGY_RECORD=1", mergedFixture)
	}
}
