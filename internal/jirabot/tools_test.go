package jirabot

import (
	"context"
	"strings"
	"testing"

	"github.com/glebteterin/consensus-datagate/internal/jira"
)

// mockJira records calls and returns canned data.
type mockJira struct {
	calls    []string
	issues   []jira.Issue
	transIDs []jira.Transition
}

func (m *mockJira) record(name string) { m.calls = append(m.calls, name) }

func (m *mockJira) Search(_ context.Context, jql string, _ int) ([]jira.Issue, error) {
	m.record("Search:" + jql)
	return m.issues, nil
}
func (m *mockJira) GetIssue(_ context.Context, key string) (*jira.Issue, error) {
	m.record("GetIssue:" + key)
	return &jira.Issue{Key: key, Summary: "x"}, nil
}
func (m *mockJira) CreateIssue(_ context.Context, project, issueType, summary, _ string) (string, error) {
	m.record("CreateIssue:" + project + "/" + issueType + "/" + summary)
	return project + "-100", nil
}
func (m *mockJira) AddComment(_ context.Context, key, _ string) error {
	m.record("AddComment:" + key)
	return nil
}
func (m *mockJira) ListTransitions(_ context.Context, key string) ([]jira.Transition, error) {
	m.record("ListTransitions:" + key)
	return m.transIDs, nil
}
func (m *mockJira) Transition(_ context.Context, key, id string) error {
	m.record("Transition:" + key + ":" + id)
	return nil
}
func (m *mockJira) FindUser(_ context.Context, q string) ([]jira.User, error) {
	m.record("FindUser:" + q)
	return []jira.User{{AccountID: "acc-1", DisplayName: q}}, nil
}
func (m *mockJira) Assign(_ context.Context, key, acc string) error {
	m.record("Assign:" + key + ":" + acc)
	return nil
}
func (m *mockJira) UpdateIssue(_ context.Context, key string, _ map[string]any) error {
	m.record("UpdateIssue:" + key)
	return nil
}

func newDispatcher(m *mockJira, dry bool) *dispatcher {
	return &dispatcher{jira: m, defaultProject: "PROJ", maxSearch: 20, dryRun: dry}
}

func TestDispatch_Routing(t *testing.T) {
	m := &mockJira{}
	d := newDispatcher(m, false)
	ctx := context.Background()

	cases := []struct {
		tool string
		args string
		want string // substring expected in recorded call
	}{
		{"search_issues", `{"jql":"project = PROJ"}`, "Search:project = PROJ"},
		{"get_issue", `{"key":"PROJ-1"}`, "GetIssue:PROJ-1"},
		{"create_issue", `{"summary":"hi"}`, "CreateIssue:PROJ/Task/hi"}, // default project + type
		{"add_comment", `{"key":"PROJ-1","body":"hello"}`, "AddComment:PROJ-1"},
		{"find_user", `{"query":"alice"}`, "FindUser:alice"},
		{"assign_issue", `{"key":"PROJ-1","account_id":"acc-1"}`, "Assign:PROJ-1:acc-1"},
		{"update_issue", `{"key":"PROJ-1","fields":{"summary":"z"}}`, "UpdateIssue:PROJ-1"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			before := len(m.calls)
			out, err := d.dispatch(ctx, tc.tool, tc.args)
			if err != nil {
				t.Fatalf("%s: %v", tc.tool, err)
			}
			if out == "" {
				t.Fatalf("%s: empty result", tc.tool)
			}
			if len(m.calls) == before || !strings.Contains(m.calls[len(m.calls)-1], tc.want) {
				t.Fatalf("%s: expected call %q, got %v", tc.tool, tc.want, m.calls)
			}
		})
	}
}

func TestDispatch_TransitionByName(t *testing.T) {
	m := &mockJira{transIDs: []jira.Transition{{ID: "31", Name: "In Progress"}}}
	d := newDispatcher(m, false)

	out, err := d.dispatch(context.Background(), "transition_issue", `{"key":"PROJ-1","transition_name":"in progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "31") {
		t.Errorf("expected resolved transition id in result: %s", out)
	}
	// Should have listed transitions then transitioned with id 31.
	if got := strings.Join(m.calls, ","); !strings.Contains(got, "ListTransitions:PROJ-1") || !strings.Contains(got, "Transition:PROJ-1:31") {
		t.Errorf("unexpected call sequence: %v", m.calls)
	}
}

func TestDispatch_DryRunBlocksWrites(t *testing.T) {
	m := &mockJira{}
	d := newDispatcher(m, true)
	ctx := context.Background()

	// Writes are skipped...
	for _, tool := range []string{"create_issue", "add_comment", "transition_issue", "assign_issue", "update_issue"} {
		out, err := d.dispatch(ctx, tool, `{"key":"PROJ-1","summary":"x","body":"y","account_id":"a","fields":{"a":1}}`)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if !strings.Contains(out, "DRY_RUN") {
			t.Errorf("%s: expected DRY_RUN skip message, got %q", tool, out)
		}
	}
	if len(m.calls) != 0 {
		t.Fatalf("dry run must not call jira writes, got %v", m.calls)
	}

	// ...but reads still work.
	if _, err := d.dispatch(ctx, "search_issues", `{"jql":"x"}`); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 1 {
		t.Fatalf("read should execute under dry run, got %v", m.calls)
	}
}

func TestDispatch_UnknownTool(t *testing.T) {
	d := newDispatcher(&mockJira{}, false)
	if _, err := d.dispatch(context.Background(), "explode", `{}`); err == nil {
		t.Fatal("expected error for unknown tool")
	}
}
