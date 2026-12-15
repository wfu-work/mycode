package workflow

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func node(id string, deps ...string) Node {
	return Node{ID: id, Provider: "synthetic", Prompt: "work on " + id, DependsOn: deps}
}

func TestValidateChecksWholeGraph(t *testing.T) {
	s := Spec{Nodes: []Node{node("final", "first"), node("first")}}
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Spec)
	}{
		{"empty", func(s *Spec) { s.Nodes = nil }},
		{"too many", func(s *Spec) { s.Nodes = make([]Node, MaxNodes+1) }},
		{"duplicate", func(s *Spec) { s.Nodes[1].ID = "final" }},
		{"empty ID", func(s *Spec) { s.Nodes[0].ID = " " }},
		{"empty provider", func(s *Spec) { s.Nodes[0].Provider = "" }},
		{"invalid label", func(s *Spec) { s.Nodes[0].Title = "bad\nlabel" }},
		{"empty prompt", func(s *Spec) { s.Nodes[1].Prompt = "  " }},
		{"long prompt", func(s *Spec) { s.Nodes[1].Prompt = strings.Repeat("x", MaxPromptBytes+1) }},
		{"repeated edge", func(s *Spec) { s.Nodes[0].DependsOn = []string{"first", "first"} }},
		{"self", func(s *Spec) { s.Nodes[0].DependsOn = []string{"final"} }},
		{"unknown", func(s *Spec) { s.Nodes[0].DependsOn[0] = "missing" }},
		{"cycle", func(s *Spec) { s.Nodes = append(s.Nodes, node("a", "b"), node("b", "c"), node("c", "a")) }},
		{"high parallelism", func(s *Spec) { s.Parallelism = MaxParallelism + 1 }},
		{"negative parallelism", func(s *Spec) { s.Parallelism = -1 }},
		{"high priority", func(s *Spec) { s.Priority = MaxPriority + 1 }},
		{"low priority", func(s *Spec) { s.Priority = MinPriority - 1 }},
		{"negative retries", func(s *Spec) { s.Nodes[0].Retries = -1 }},
		{"high retries", func(s *Spec) { s.Nodes[0].Retries = MaxRetries + 1 }},
		{"negative timeout", func(s *Spec) { s.Nodes[0].TimeoutSeconds = -1 }},
		{"long timeout", func(s *Spec) { s.Nodes[0].TimeoutSeconds = MaxTimeoutSeconds + 1 }},
		{"negative tokens", func(s *Spec) { s.TokenBudget = -1 }},
		{"negative cost", func(s *Spec) { s.CostBudgetUSD = -1 }},
		{"nan", func(s *Spec) { s.CostBudgetUSD = math.NaN() }},
		{"inf", func(s *Spec) { s.CostBudgetUSD = math.Inf(1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := s.Clone()
			tc.change(&bad)
			if err := Validate(bad); err == nil {
				t.Fatal("accepted invalid workflow")
			}
		})
	}
	if err := Validate(s); err != nil {
		t.Fatal("clone mutated the original graph", err)
	}
	limit := Spec{Parallelism: MaxParallelism}
	for i := range MaxNodes {
		n := node(fmt.Sprint(i))
		n.Retries, n.TimeoutSeconds = MaxRetries, MaxTimeoutSeconds
		for j := range i {
			n.DependsOn = append(n.DependsOn, fmt.Sprint(j))
		}
		limit.Nodes = append(limit.Nodes, n)
	}
	limit.Nodes[0].Prompt = strings.Repeat("x", MaxPromptBytes)
	if err := Validate(limit); err != nil {
		t.Fatal("valid boundary", err)
	}
}
