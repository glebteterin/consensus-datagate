package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newTestClient spins up an httptest server with the given handler and returns a
// client pointed at it.
func newTestClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL, "bot@acme.com", "tok")
}

func TestSearch(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/search/jql" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if u, _, _ := r.BasicAuth(); u != "bot@acme.com" {
			t.Errorf("missing/incorrect basic auth user: %q", u)
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["jql"] != "project = PROJ" {
			t.Errorf("jql not forwarded: %v", body["jql"])
		}
		io.WriteString(w, `{"issues":[{"key":"PROJ-1","fields":{"summary":"Bug","status":{"name":"Open"},"issuetype":{"name":"Bug"},"assignee":{"displayName":"Alice"}}}]}`)
	})

	issues, err := c.Search(context.Background(), "project = PROJ", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 {
		t.Fatalf("want 1 issue, got %d", len(issues))
	}
	got := issues[0]
	if got.Key != "PROJ-1" || got.Status != "Open" || got.Assignee != "Alice" || got.Type != "Bug" {
		t.Errorf("mapping wrong: %+v", got)
	}
	if got.URL == "" {
		t.Errorf("expected derived browse URL")
	}
}

func TestGetIssue(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/rest/api/3/issue/PROJ-7" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"key":"PROJ-7","fields":{"summary":"Title","priority":{"name":"High"}}}`)
	})

	iss, err := c.GetIssue(context.Background(), "PROJ-7")
	if err != nil {
		t.Fatal(err)
	}
	if iss.Key != "PROJ-7" || iss.Priority != "High" {
		t.Errorf("mapping wrong: %+v", iss)
	}
}

func TestCreateIssue_ADFDescription(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/issue" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Fields struct {
				Project     map[string]any `json:"project"`
				Description map[string]any `json:"description"`
			} `json:"fields"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Fields.Project["key"] != "PROJ" {
			t.Errorf("project key not forwarded: %v", body.Fields.Project)
		}
		if body.Fields.Description["type"] != "doc" {
			t.Errorf("description not ADF-wrapped: %v", body.Fields.Description)
		}
		io.WriteString(w, `{"key":"PROJ-99"}`)
	})

	key, err := c.CreateIssue(context.Background(), "PROJ", "Task", "Do it", "Details here")
	if err != nil {
		t.Fatal(err)
	}
	if key != "PROJ-99" {
		t.Errorf("want PROJ-99, got %q", key)
	}
}

func TestAddComment_ADF(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/3/issue/PROJ-1/comment" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var body struct {
			Body map[string]any `json:"body"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Body["type"] != "doc" {
			t.Errorf("comment not ADF-wrapped: %v", body.Body)
		}
		w.WriteHeader(http.StatusCreated)
	})

	if err := c.AddComment(context.Background(), "PROJ-1", "looking into it"); err != nil {
		t.Fatal(err)
	}
}

func TestTransitions(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			io.WriteString(w, `{"transitions":[{"id":"31","name":"In Progress","to":{"name":"In Progress"}}]}`)
		case http.MethodPost:
			var body struct {
				Transition map[string]any `json:"transition"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Transition["id"] != "31" {
				t.Errorf("transition id not forwarded: %v", body.Transition)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	})

	ts, err := c.ListTransitions(context.Background(), "PROJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 1 || ts[0].ID != "31" || ts[0].Name != "In Progress" {
		t.Fatalf("transitions mapping wrong: %+v", ts)
	}
	if err := c.Transition(context.Background(), "PROJ-1", "31"); err != nil {
		t.Fatal(err)
	}
}

func TestErrorStatusSurfaced(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"errorMessages":["bad jql"]}`)
	})
	if _, err := c.Search(context.Background(), "???", 10); err == nil {
		t.Fatal("expected error on 400 response")
	}
}
