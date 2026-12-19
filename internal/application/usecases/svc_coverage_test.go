package usecases_test

import (
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// svcCoverage counts, across one or more rapid.Check runs, which actions of the service
// model ran and which outcomes they produced ("test your generators", Hughes section 4).
// A nil *svcCoverage counts nothing, so the plain property and its coverage twin share one
// harness.
type svcCoverage struct {
	declared map[string]bool
	actions  map[string]int
	outcomes map[string]int
}

func newSvcCoverage() *svcCoverage {
	return &svcCoverage{declared: map[string]bool{}, actions: map[string]int{}, outcomes: map[string]int{}}
}

func (c *svcCoverage) ran(outcome string) {
	if c != nil {
		c.outcomes[outcome]++
	}
}

// repeat runs t.Repeat over actions with check as the invariant action ("").
func (c *svcCoverage) repeat(t *rapid.T, actions map[string]func(*rapid.T), check func(*rapid.T)) {
	wrapped := make(map[string]func(*rapid.T), len(actions)+1)
	for name, act := range actions {
		if c != nil {
			c.declared[name] = true
		}
		wrapped[name] = func(t *rapid.T) {
			act(t)
			if c != nil {
				c.actions[name]++
			}
		}
	}
	wrapped[""] = check
	t.Repeat(wrapped)
}

// require fails unless every declared action ran and every outcome in outcomes happened.
func (c *svcCoverage) require(t *testing.T, outcomes ...string) {
	t.Helper()
	var missing []string
	for name := range c.declared {
		if c.actions[name] == 0 {
			missing = append(missing, "action "+name)
		}
	}
	for _, o := range outcomes {
		if c.outcomes[o] == 0 {
			missing = append(missing, "outcome "+o)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (actions %v, outcomes %v)", missing, c.actions, c.outcomes)
	}
	t.Logf("actions %v\noutcomes %v", c.actions, c.outcomes)
}
