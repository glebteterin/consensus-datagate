package approver

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/glebteterin/consensus-datagate/internal/config"
	"github.com/glebteterin/consensus-datagate/internal/criteria"
	"github.com/glebteterin/consensus-datagate/internal/github"
	"github.com/glebteterin/consensus-datagate/internal/llm"
)

// mockGH records calls and returns canned values.
type mockGH struct {
	prs            []github.PR
	approved       bool            // HasApprovedBy result regardless of login
	approvedLogins map[string]bool // per-login HasApprovedBy result
	green          bool            // ChecksGreen result
	approveN       int
	mergeN         int
	lastReview     string
}

func (m *mockGH) Login(context.Context) (string, error) { return "bot", nil }
func (m *mockGH) ListOpenPRs(context.Context, string) ([]github.PR, error) {
	return m.prs, nil
}
func (m *mockGH) Diff(context.Context, string, string, int, int) (string, error) {
	return "diff", nil
}
func (m *mockGH) HasApprovedBy(_ context.Context, _, _ string, _ int, login string) (bool, error) {
	return m.approved || m.approvedLogins[login], nil
}
func (m *mockGH) ChecksGreen(context.Context, string, string, int) (bool, error) {
	return m.green, nil
}
func (m *mockGH) Approve(_ context.Context, _, _ string, _ int, body string) error {
	m.approveN++
	m.lastReview = body
	return nil
}
func (m *mockGH) Merge(context.Context, string, string, int, config.MergeMethod) error {
	m.mergeN++
	return nil
}

// mockEval returns a fixed set of matched criteria and counts invocations.
type mockEval struct {
	matched []string
	calls   int
}

func (m *mockEval) Evaluate(context.Context, llm.PRContext, []criteria.Criterion) ([]string, string, error) {
	m.calls++
	return m.matched, "because", nil
}

func testCriteria() []criteria.Criterion {
	return []criteria.Criterion{
		{Name: "docs", Description: "docs", Approve: true},
		{Name: "ci", Description: "ci", Approve: false},
		{Name: "release-bot", Description: "authored by release bot", Approve: true, AltToken: true},
	}
}

func newApprover(cfg *config.Config, gh github.Client, eval llm.Evaluator) *Approver {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, testCriteria(), gh, nil, eval, "bot", "", log)
}

func newApproverAlt(cfg *config.Config, gh, altGH github.Client, eval llm.Evaluator) *Approver {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, testCriteria(), gh, altGH, eval, "bot", "altbot", log)
}

func baseCfg() *config.Config {
	return &config.Config{
		GitHubOrg:    "acme",
		MergeMethod:  config.MergeSquash,
		RequireCheck: true,
		MaxDiffBytes: 1000,
	}
}

func TestProcess_ApproveAndMerge(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: true}
	app := newApprover(baseCfg(), gh, &mockEval{matched: []string{"docs"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 1 || gh.mergeN != 1 {
		t.Fatalf("want approve=1 merge=1, got approve=%d merge=%d", gh.approveN, gh.mergeN)
	}
}

func TestProcess_RejectSkips(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: true}
	app := newApprover(baseCfg(), gh, &mockEval{matched: []string{"docs", "ci"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 0 || gh.mergeN != 0 {
		t.Fatalf("rejected PR must not be touched, got approve=%d merge=%d", gh.approveN, gh.mergeN)
	}
}

func TestProcess_DeclinedPR_CachedAcrossPolls(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1, HeadSHA: "sha1"}}, green: true}
	eval := &mockEval{matched: []string{"docs", "ci"}} // ci is blocking -> declined
	app := newApprover(baseCfg(), gh, eval)

	for i := 0; i < 3; i++ {
		if err := app.pollOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if eval.calls != 1 {
		t.Fatalf("declined PR must be evaluated once and then cached, got %d eval calls", eval.calls)
	}

	// A new commit (different head SHA) busts the cache and re-evaluates.
	gh.prs[0].HeadSHA = "sha2"
	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if eval.calls != 2 {
		t.Fatalf("changed PR must be re-evaluated, got %d eval calls", eval.calls)
	}
}

func TestPruneDeclined_DropsClosedPRs(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1, HeadSHA: "sha1"}}, green: true}
	app := newApprover(baseCfg(), gh, &mockEval{matched: []string{"ci"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(app.declined) != 1 {
		t.Fatalf("want 1 cached decline, got %d", len(app.declined))
	}

	// PR no longer open: the next poll must evict its cache entry.
	gh.prs = nil
	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(app.declined) != 0 {
		t.Fatalf("closed PR must be pruned from cache, got %d entries", len(app.declined))
	}
}

func TestProcess_ChecksNotGreen_ApprovesButDefersMerge(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: false}
	app := newApprover(baseCfg(), gh, &mockEval{matched: []string{"docs"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 1 {
		t.Fatalf("want approve=1, got %d", gh.approveN)
	}
	if gh.mergeN != 0 {
		t.Fatalf("must not merge when checks not green, got merge=%d", gh.mergeN)
	}
}

func TestProcess_AlreadyApproved_MergesWithoutReapproving(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, approved: true, green: true}
	app := newApprover(baseCfg(), gh, &mockEval{matched: []string{"docs"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 0 {
		t.Fatalf("must not re-approve, got approve=%d", gh.approveN)
	}
	if gh.mergeN != 1 {
		t.Fatalf("want merge=1, got %d", gh.mergeN)
	}
}

func TestProcess_DryRun_NoWrites(t *testing.T) {
	cfg := baseCfg()
	cfg.DryRun = true
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: true}
	app := newApprover(cfg, gh, &mockEval{matched: []string{"docs"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 0 || gh.mergeN != 0 {
		t.Fatalf("dry run must not write, got approve=%d merge=%d", gh.approveN, gh.mergeN)
	}
}

func TestProcess_AltToken_ApprovesWithAltMergesWithPrimary(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: true}
	alt := &mockGH{}
	app := newApproverAlt(baseCfg(), gh, alt, &mockEval{matched: []string{"release-bot"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Approval must come from the alternative client only.
	if alt.approveN != 1 || gh.approveN != 0 {
		t.Fatalf("want alt approve=1 primary approve=0, got alt=%d primary=%d", alt.approveN, gh.approveN)
	}
	// Merge must use the primary client only.
	if gh.mergeN != 1 || alt.mergeN != 0 {
		t.Fatalf("want primary merge=1 alt merge=0, got primary=%d alt=%d", gh.mergeN, alt.mergeN)
	}
}

func TestProcess_AltToken_NonAltRuleUsesPrimary(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, green: true}
	alt := &mockGH{}
	app := newApproverAlt(baseCfg(), gh, alt, &mockEval{matched: []string{"docs"}})

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gh.approveN != 1 || gh.mergeN != 1 || alt.approveN != 0 {
		t.Fatalf("non-alt rule should use primary only, got primary approve=%d merge=%d, alt approve=%d",
			gh.approveN, gh.mergeN, alt.approveN)
	}
}

func TestProcess_AlreadyApprovedByAltLogin_SkipsEvalAndMergesPrimary(t *testing.T) {
	gh := &mockGH{prs: []github.PR{{Repo: "r", Number: 1}}, approvedLogins: map[string]bool{"altbot": true}, green: true}
	alt := &mockGH{}
	eval := &mockEval{matched: []string{"release-bot"}}
	app := newApproverAlt(baseCfg(), gh, alt, eval)

	if err := app.pollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if eval.calls != 0 {
		t.Fatalf("must not re-evaluate when already approved by alt identity, got %d eval calls", eval.calls)
	}
	if gh.approveN != 0 || alt.approveN != 0 {
		t.Fatalf("must not re-approve, got primary=%d alt=%d", gh.approveN, alt.approveN)
	}
	if gh.mergeN != 1 {
		t.Fatalf("want primary merge=1, got %d", gh.mergeN)
	}
}
