package deploy_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/advisor"
)

// Both documents promise the complete list of advisor rules.
func TestDocs_ListEveryAdvisorRule(t *testing.T) {
	for _, path := range []string{"../README.md", "sql/README.md"} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		for _, r := range advisor.All() {
			require.True(t, strings.Contains(string(raw), "`"+r.ID()+"`"), "%s does not list the rule %s", path, r.ID())
		}
	}
}
