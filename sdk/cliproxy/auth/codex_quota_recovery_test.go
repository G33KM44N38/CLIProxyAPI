package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestCodexQuotaPollRecoversManualReset(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		recover    bool
	}{
		{"reset", `{"rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0,"reset_after_seconds":600}}}`, true},
		{"exhausted", `{"rate_limit":{"allowed":false,"limit_reached":true}}`, false},
		{"contradictory", `{"rate_limit":{"allowed":true,"limit_reached":false,"secondary_window":{"used_percent":100,"reset_after_seconds":600}}}`, false},
		{"missing", `{"rate_limit":{"allowed":true}}`, false},
		{"missing-reset", `{"rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
			defer server.Close()
			base, _ := url.Parse(server.URL)
			m := NewManager(nil, &SoonestResetFirstSelector{}, nil)
			m.RegisterExecutor(&codexResetExecutor{base: base})
			a := resetTestAuth("manual-reset", 0, time.Time{})
			a.Metadata = map[string]any{"access_token": "fixture", "account_id": "manual-reset"}
			if _, err := m.Register(context.Background(), a); err != nil {
				t.Fatal(err)
			}
			m.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-test", CredentialScope: false, Error: &Error{HTTPStatus: 429, Message: `{"error":{"type":"usage_limit_reached","limit_window_minutes":10080}}`}})
			before, _ := m.GetByID(a.ID)
			if !before.ModelStates["gpt-test"].Quota.Exceeded {
				t.Fatal("quota fixture was not blocked")
			}
			for _, done := range m.pollCodexQuotas(context.Background()) {
				<-done
			}
			after, _ := m.GetByID(a.ID)
			if got := after.ModelStates["gpt-test"].Quota.Exceeded; got == tc.recover {
				t.Fatalf("quota exceeded=%v, want %v", got, !tc.recover)
			}
			if tc.recover && (after.Unavailable || after.ModelStates["gpt-test"].Unavailable) {
				t.Fatal("recovered account remains unavailable")
			}
		})
	}
}

func TestCodexQuotaPollPreservesNewerAndUnrelatedFailures(t *testing.T) {
	for _, scenario := range []string{"newer-quota", "mixed-transient", "mixed-unauthorized", "model-only", "challenge"} {
		t.Run(scenario, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
				fmt.Fprint(w, `{"rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0,"reset_after_seconds":600}}}`)
			}))
			defer server.Close()
			base, _ := url.Parse(server.URL)
			m := NewManager(nil, &SoonestResetFirstSelector{}, nil)
			m.RegisterExecutor(&codexResetExecutor{base: base})
			a := resetTestAuth("preserved-"+scenario, 0, time.Time{})
			a.Metadata = map[string]any{"access_token": "fixture", "account_id": a.ID}
			if _, err := m.Register(context.Background(), a); err != nil {
				t.Fatal(err)
			}
			quota := Result{AuthID: a.ID, Provider: "codex", Model: "gpt-test", CredentialScope: scenario != "model-only", Error: &Error{HTTPStatus: 429, Message: `{"error":{"type":"usage_limit_reached","limit_window_minutes":10080}}`}}
			if scenario == "model-only" {
				quota.Error.Message = `{"error":{"type":"usage_limit_reached","limit_name":"spark","limit_window_minutes":300}}`
			}
			m.MarkResult(context.Background(), quota)
			if scenario == "mixed-transient" {
				code := 503
				if scenario == "mixed-unauthorized" {
					code = 401
				}
				m.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "other", Error: &Error{HTTPStatus: code, Message: "unrelated failure"}})
			}
			if scenario == "challenge" {
				m.mu.Lock()
				m.auths[a.ID].ModelStates["gpt-test"].Quota.Reason = "cloudflare challenge"
				m.mu.Unlock()
			}
			done := m.pollCodexQuotas(context.Background())
			<-entered
			if scenario == "mixed-unauthorized" {
				m.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "other", Error: &Error{HTTPStatus: 401, Message: "unauthorized"}})
			}
			if scenario == "newer-quota" {
				m.MarkResult(context.Background(), quota)
			}
			before, _ := m.GetByID(a.ID)
			close(release)
			for _, c := range done {
				<-c
			}
			after, _ := m.GetByID(a.ID)
			if !after.ModelStates["gpt-test"].Quota.Exceeded || !after.ModelStates["gpt-test"].NextRetryAfter.Equal(before.ModelStates["gpt-test"].NextRetryAfter) {
				t.Fatal("probe cleared an unproven or newer failure")
			}
			if after.Generation != before.Generation {
				t.Fatalf("probe changed failure generation %d to %d", before.Generation, after.Generation)
			}
			if scenario == "mixed-transient" || scenario == "mixed-unauthorized" {
				if after.ModelStates["other"].LastError.HTTPStatus != before.ModelStates["other"].LastError.HTTPStatus {
					t.Fatal("unrelated error was changed")
				}
			}
		})
	}
}
