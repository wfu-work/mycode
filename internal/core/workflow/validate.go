package workflow

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// These labels appear in retained, single-line status summaries.
func validLabel(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

// Validate checks the entire graph before any session can be created.
func Validate(spec Spec) error {
	_, err := dependencies(spec)
	return err
}

// Resolve edge indices in declaration order. This both stabilizes validation
// errors and fixes the order of predecessor context independent of timing.
func dependencies(spec Spec) ([][]int, error) {
	if len(spec.Nodes) == 0 || len(spec.Nodes) > MaxNodes {
		return nil, fmt.Errorf("workflow must contain 1 to %d nodes", MaxNodes)
	}
	if spec.Parallelism < 0 || spec.Parallelism > MaxParallelism {
		return nil, fmt.Errorf("parallelism must be between 0 and %d", MaxParallelism)
	}
	if spec.Priority < MinPriority || spec.Priority > MaxPriority {
		return nil, fmt.Errorf("priority must be between %d and %d", MinPriority, MaxPriority)
	}
	if spec.TokenBudget < 0 || spec.CostBudgetUSD < 0 || math.IsNaN(spec.CostBudgetUSD) || math.IsInf(spec.CostBudgetUSD, 0) {
		return nil, errors.New("workflow budgets must be finite and non-negative")
	}

	if !validLabel(spec.Title, 512) || !validLabel(spec.RepoID, 512) || strings.TrimSpace(spec.RepoID) != spec.RepoID {
		return nil, errors.New("invalid workflow title or repository ID")
	}
	index := make(map[string]int, len(spec.Nodes))
	for i, n := range spec.Nodes {
		switch {
		case n.ID == "" || strings.TrimSpace(n.ID) != n.ID || !validLabel(n.ID, 128):
			return nil, fmt.Errorf("node %d needs an ID without surrounding whitespace", i+1)
		case n.Provider == "" || strings.TrimSpace(n.Provider) != n.Provider || !validLabel(n.Provider, 128):
			return nil, fmt.Errorf("node %d needs a provider", i+1)
		case !validLabel(n.Title, 512) || !validLabel(n.Model, 512):
			return nil, fmt.Errorf("node %d has an invalid title or model", i+1)
		case len(n.Prompt) > MaxPromptBytes || strings.TrimSpace(n.Prompt) == "" || !utf8.ValidString(n.Prompt):
			return nil, fmt.Errorf("node %d needs a non-empty UTF-8 prompt of at most %d bytes", i+1, MaxPromptBytes)
		case n.CodeFrom != "" && (spec.RepoID == "" || !slices.Contains(n.DependsOn, n.CodeFrom)):
			return nil, fmt.Errorf("node %d needs a direct code dependency and Git project", i+1)
		case n.Check != "" && (spec.RepoID == "" || !validLabel(n.Check, 256) || strings.TrimSpace(n.Check) != n.Check):
			return nil, fmt.Errorf("invalid check for node %d", i+1)
		case n.Retries < 0 || n.Retries > MaxRetries:
			return nil, fmt.Errorf("node %d retries must be between 0 and %d", i+1, MaxRetries)
		case n.TimeoutSeconds < 0 || n.TimeoutSeconds > MaxTimeoutSeconds:
			return nil, fmt.Errorf("node %d timeout must be between 0 and %d seconds", i+1, MaxTimeoutSeconds)
		}
		if _, exists := index[n.ID]; exists {
			return nil, fmt.Errorf("node %d has a duplicate ID", i+1)
		}
		index[n.ID] = i
	}

	parents := make([][]int, len(spec.Nodes))
	for i, n := range spec.Nodes {
		var seen [MaxNodes]bool
		for _, id := range n.DependsOn {
			j, ok := index[id]
			switch {
			case !ok:
				return nil, fmt.Errorf("node %d references an unknown dependency", i+1)
			case j == i:
				return nil, fmt.Errorf("node %d depends on itself", i+1)
			case seen[j]:
				return nil, fmt.Errorf("node %d repeats a dependency", i+1)
			}
			seen[j] = true
			parents[i] = append(parents[i], j)
		}
	}

	var visiting, visited [MaxNodes]bool
	var cyclic func(int) bool
	cyclic = func(i int) bool {
		if visited[i] {
			return false
		}
		if visiting[i] {
			return true
		}
		visiting[i] = true
		for _, j := range parents[i] {
			if cyclic(j) {
				return true
			}
		}
		visiting[i], visited[i] = false, true
		return false
	}
	for i := range parents {
		if cyclic(i) {
			return nil, errors.New("workflow contains a dependency cycle")
		}
	}
	return parents, validateReview(spec.Nodes, parents)
}
