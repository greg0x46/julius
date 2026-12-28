package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

var goalResponseKeys = []string{
	"id", "name", "metric", "target_amount", "target_date", "notes", "is_active", "contribution_day",
	"current_value", "progress", "projection", "currency_code", "created_at", "updated_at",
}

func TestGoalLifecycleOverHTTP(t *testing.T) {
	srv, conn := newTestServer(t)

	if body := investmentRawBody(t, srv, "/api/goals"); body != `{"items":[]}` {
		t.Errorf("empty goal list = %s, want an items envelope with an empty array", body)
	}

	// 1000.50 invested through the provider counts toward the goal.
	insertInvestment(t, conn)

	created := investmentCall(t, srv, http.MethodPost, "/api/goals", map[string]any{
		"name": "Primeiro milhão", "metric": "invested_value", "target_amount": "2001.00",
		"target_date": "2027-12-31", "notes": "longo prazo",
	}, http.StatusCreated)
	assertInvestmentKeys(t, "goal", created, goalResponseKeys)
	id := investmentID(t, created)
	if created["metric"] != "invested_value" || created["currency_code"] != "BRL" || created["notes"] != "longo prazo" {
		t.Errorf("created = %+v", created)
	}
	if created["target_date"] != "2027-12-31" {
		t.Errorf("target_date = %v, want a plain YYYY-MM-DD", created["target_date"])
	}
	assertMoney(t, "target_amount", created["target_amount"], "2001.00")
	assertMoney(t, "current_value", created["current_value"], "1000.50")
	assertMoney(t, "progress", created["progress"], "0.5")

	// A dated goal is projected to its date; with no measurable history the
	// projection assumes no appreciation.
	projection, _ := created["projection"].(map[string]any)
	assertInvestmentKeys(t, "projection", projection, []string{
		"status", "months_remaining", "monthly_return", "return_from", "return_partial",
		"projected_value", "projected_progress", "missing_this_month", "required_monthly_contribution", "average_monthly_contribution", "average_contribution_partial",
	})
	if projection["status"] != "behind" || projection["monthly_return"] != nil || projection["return_from"] != nil {
		t.Errorf("projection = %+v", projection)
	}
	assertMoney(t, "projected_value", projection["projected_value"], "1000.50")
	assertMoney(t, "projected_progress", projection["projected_progress"], "0.5")

	// A bare JSON number is read from its literal text, and the date is optional.
	second := investmentCall(t, srv, http.MethodPost, "/api/goals", map[string]any{
		"name": "Viagem", "metric": "invested_value", "target_amount": 5000,
	}, http.StatusCreated)
	if second["target_date"] != nil || second["notes"] != nil {
		t.Errorf("optional fields = %+v", second)
	}
	assertMoney(t, "second target", second["target_amount"], "5000")
	if second["projection"] != nil {
		t.Errorf("undated goal projection = %+v, want null", second["projection"])
	}

	items := investmentItems(t, srv, "/api/goals")
	if len(items) != 2 || items[0]["id"] != id {
		t.Fatalf("list = %+v, want both goals in creation order", items)
	}
	assertInvestmentKeys(t, "goal (list)", items[0], goalResponseKeys)

	updated := investmentCall(t, srv, http.MethodPut, "/api/goals/"+id, map[string]any{
		"name": "Reserva", "metric": "invested_value", "target_amount": "1000.50", "target_date": nil, "notes": nil,
	}, http.StatusOK)
	if updated["name"] != "Reserva" || updated["target_date"] != nil || updated["notes"] != nil {
		t.Errorf("update = %+v", updated)
	}
	assertMoney(t, "progress", updated["progress"], "1")

	investmentCall(t, srv, http.MethodDelete, "/api/goals/"+id, nil, http.StatusNoContent)
	if items := investmentItems(t, srv, "/api/goals"); len(items) != 1 {
		t.Errorf("list after delete = %+v", items)
	}
}

func TestActiveGoalContributionEntersTheTimeline(t *testing.T) {
	srv, _ := newTestServer(t)
	today := time.Now().UTC()
	target := time.Date(today.Year()+1, today.Month(), 28, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	create := func(name string) string {
		return investmentID(t, investmentCall(t, srv, http.MethodPost, "/api/goals", map[string]any{
			"name": name, "metric": "invested_value", "target_amount": "130000", "target_date": target, "contribution_day": 10,
		}, http.StatusCreated))
	}
	first, second := create("Reserva"), create("Casa")
	contributions := func() []map[string]any {
		body := investmentCall(t, srv, http.MethodGet, "/api/timeline?reference_date="+today.Format(time.DateOnly)+
			"&from="+today.Format(time.DateOnly)+"&to="+target, nil, http.StatusOK)
		var out []map[string]any
		for _, raw := range body["base"].(map[string]any)["entries"].([]any) {
			if entry := raw.(map[string]any); entry["source"] == "meta" {
				out = append(out, entry)
			}
		}
		return out
	}
	if got := contributions(); len(got) != 0 {
		t.Fatalf("no goal is active, got %+v", got)
	}
	activate := func(id string, on bool) {
		t.Helper()
		if got := investmentCall(t, srv, http.MethodPut, "/api/goals/"+id+"/active", map[string]any{"is_active": on}, http.StatusOK); got["is_active"] != on {
			t.Fatalf("activate = %+v", got)
		}
	}
	activate(first, true)
	activate(second, true)
	active := 0
	for _, g := range investmentItems(t, srv, "/api/goals") {
		if g["is_active"] == true {
			active++
		}
	}
	got := contributions()
	if active != 1 || len(got) < 12 || got[0]["description"] != "Aporte: Casa" || got[0]["tier"] != "projetado" {
		t.Fatalf("active = %d, contributions = %+v", active, got)
	}
	activate(second, false)
	if got := contributions(); len(got) != 0 {
		t.Fatalf("deactivated goal still projected: %+v", got)
	}

	const missing = "/api/goals/11111111-1111-4111-8111-111111111111/active"
	if slug := investmentProblem(t, srv, http.MethodPut, missing, map[string]any{"is_active": true}, http.StatusNotFound); slug != "goal-not-found" {
		t.Errorf("slug = %q", slug)
	}
	if slug := investmentProblem(t, srv, http.MethodPut, "/api/goals/"+first+"/active", map[string]any{}, http.StatusBadRequest); slug != "invalid-goal-input" {
		t.Errorf("slug = %q", slug)
	}
}

func TestGoalRefusalsOverHTTP(t *testing.T) {
	srv, _ := newTestServer(t)
	valid := func(overrides map[string]any) map[string]any {
		body := map[string]any{"name": "x", "metric": "invested_value", "target_amount": "100"}
		for key, value := range overrides {
			body[key] = value
		}
		return body
	}
	for name, body := range map[string]map[string]any{
		"empty name":      valid(map[string]any{"name": ""}),
		"no target":       valid(map[string]any{"target_amount": nil}),
		"zero target":     valid(map[string]any{"target_amount": "0"}),
		"negative target": valid(map[string]any{"target_amount": "-5"}),
		"text target":     valid(map[string]any{"target_amount": "cem"}),
		"bad date":        valid(map[string]any{"target_date": "31/12/2027"}),
		"unknown metric":  valid(map[string]any{"metric": "net_worth"}),
		"missing metric":  valid(map[string]any{"metric": ""}),
		"day zero":        valid(map[string]any{"contribution_day": 0}),
		"day 32":          valid(map[string]any{"contribution_day": 32}),
		"unknown field":   valid(map[string]any{"portfolio_id": "x"}),
	} {
		t.Run(name, func(t *testing.T) {
			if slug := investmentProblem(t, srv, http.MethodPost, "/api/goals", body, http.StatusBadRequest); slug != "invalid-goal-input" {
				t.Errorf("slug = %q", slug)
			}
		})
	}

	const missing = "/api/goals/11111111-1111-4111-8111-111111111111"
	if slug := investmentProblem(t, srv, http.MethodPut, missing, valid(nil), http.StatusNotFound); slug != "goal-not-found" {
		t.Errorf("update missing slug = %q", slug)
	}
	if slug := investmentProblem(t, srv, http.MethodDelete, missing, nil, http.StatusNotFound); slug != "goal-not-found" {
		t.Errorf("delete missing slug = %q", slug)
	}
	if items := investmentItems(t, srv, "/api/goals"); len(items) != 0 {
		t.Errorf("refused requests persisted goals: %+v", items)
	}
}
