package criteria

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		want    int
		wantErr bool
	}{
		{
			name: "valid",
			json: `[{"name":"docs","description":"docs only","approve":true},
			        {"name":"ci","description":"touches ci","approve":false}]`,
			want: 2,
		},
		{"empty array", `[]`, 0, true},
		{"malformed", `not json`, 0, true},
		{"missing name", `[{"description":"x","approve":true}]`, 0, true},
		{"missing description", `[{"name":"x","approve":true}]`, 0, true},
		{"duplicate name", `[{"name":"x","description":"a","approve":true},{"name":"x","description":"b","approve":false}]`, 0, true},
		{"unknown field", `[{"name":"x","description":"a","approve":true,"bogus":1}]`, 0, true},
		{"altToken accepted", `[{"name":"x","description":"a","approve":true,"altToken":true}]`, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.json))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if err == nil && len(got) != tt.want {
				t.Fatalf("got %d criteria, want %d", len(got), tt.want)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	all := []Criterion{
		{Name: "docs", Description: "docs", Approve: true},
		{Name: "small", Description: "small", Approve: true},
		{Name: "ci", Description: "ci", Approve: false},
		{Name: "release-bot", Description: "authored by release bot", Approve: true, AltToken: true},
		{Name: "blocked-alt", Description: "alt flag on a rejecter (ignored)", Approve: false, AltToken: true},
	}

	tests := []struct {
		name        string
		matched     []string
		wantApprove bool
		wantAlt     bool
	}{
		{"reject wins over approve", []string{"docs", "ci"}, false, false},
		{"only approvers", []string{"docs", "small"}, true, false},
		{"single approver", []string{"docs"}, true, false},
		{"only rejecter", []string{"ci"}, false, false},
		{"nothing matched", nil, false, false},
		{"unknown names ignored", []string{"nope", "docs"}, true, false},
		{"unknown reject-equivalent ignored", []string{"nope"}, false, false},
		{"alt-token approver", []string{"release-bot"}, true, true},
		{"alt-token mixed with plain approver", []string{"docs", "release-bot"}, true, true},
		{"alt flag on rejecter does not approve", []string{"blocked-alt"}, false, false},
		{"reject overrides alt approver", []string{"release-bot", "ci"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Decide(all, tt.matched)
			if d.Approve != tt.wantApprove {
				t.Fatalf("Approve = %v, want %v (reason: %s)", d.Approve, tt.wantApprove, d.Reason)
			}
			if d.UseAltToken != tt.wantAlt {
				t.Fatalf("UseAltToken = %v, want %v (reason: %s)", d.UseAltToken, tt.wantAlt, d.Reason)
			}
		})
	}
}

func TestRequiresAltToken(t *testing.T) {
	without := []Criterion{{Name: "a", Approve: true}}
	if RequiresAltToken(without) {
		t.Error("did not expect alt token requirement")
	}
	with := []Criterion{{Name: "a", Approve: true}, {Name: "b", Approve: true, AltToken: true}}
	if !RequiresAltToken(with) {
		t.Error("expected alt token requirement")
	}
}
