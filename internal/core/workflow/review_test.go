package workflow

import "testing"

func TestStrictReviewDecision(t *testing.T) {
	for _, result := range []string{
		"looks good", `{"verdict":"pass"}`, `{"verdict":"pass","findings":null}`,
		`{"verdict":"pass","findings":["bug"]}`,
		`{"verdict":"pass","findings":[],"extra":true}`,
		`{"verdict":"changes_requested","verdict":"pass","findings":[]}`,
		`{"verdict":"changes_requested","findings":[" "]}`,
		`{"verdict":"pass","findings":[]} trailing`,
	} {
		if v, _ := verdict(result); v != "" {
			t.Errorf("accepted ambiguous reply %q", result)
		}
	}
}
