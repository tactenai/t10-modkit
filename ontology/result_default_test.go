package ontology_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/tactenai/t10-modkit/ontology"
)

type thing struct{ ID string }

// An action that answers an empty Result has the object it acted on as its
// answer, as Result says, so a confirm or a group confirm names it.
func TestAnEmptyResultAnswersTheObjectActedOn(t *testing.T) {
	reg := ontology.New(ontology.Options[string]{Module: "m", Prefix: "m",
		Authenticate: func(*http.Request) (string, ontology.Token, error) { return "u", ontology.PersonToken, nil },
		Who:          func(string) ontology.Who { return ontology.Who{Tenant: "t", User: "u"} },
		Can:          func(string, string) bool { return true }})
	ontology.AddObject(reg, ontology.ObjectType[string, thing]{Name: "thing", Label: "Thing", LabelZh: "物", Title: "name",
		Properties: map[string]ontology.Property{"name": {Type: ontology.String}},
		Search:     func(context.Context, string, ontology.Query) ([]thing, error) { return []thing{{ID: "t1"}}, nil },
		Get:        func(_ context.Context, _ string, id string) (thing, error) { return thing{ID: id}, nil },
		View: func(_ context.Context, _ string, r thing) ontology.Object {
			return ontology.Object{ID: r.ID, Title: "One", Revision: 1, Properties: map[string]any{"name": "One"}}
		}})
	ontology.AddAction(reg, ontology.ActionType[string, thing]{Name: "thing.touch", Label: "Touch", LabelZh: "碰", On: "thing", Permission: "m:x", Agent: ontology.Never,
		Apply: func(context.Context, string, thing, ontology.Input) (ontology.Result, error) {
			return ontology.Result{}, nil
		}})
	out, err := reg.Apply(context.Background(), "u", "thing.touch", ontology.ActionRequest{Object: "m:thing:t1", Revision: 1}, ontology.Input{Via: "person"})
	if err != nil || out.Object == nil || out.Object.Ref != "m:thing:t1" {
		t.Fatalf("answer: %+v %v", out.Object, err)
	}
}
