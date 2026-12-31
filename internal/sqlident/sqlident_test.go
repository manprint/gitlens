package sqlident

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIDXS016_Quote(t *testing.T) {
	cases := map[string]string{
		"res_partner": "res_partner", "Order": `"Order"`, `a"b`: `"a""b"`, "order": `"order"`, "user": `"user"`,
		"1abc": `"1abc"`, "a-b": `"a-b"`, "": `""`, "_x1": "_x1", "a$1": "a$1", "ünï": `"ünï"`,
	}
	for in, want := range cases {
		require.Equal(t, want, Quote(in), in)
	}
}

// The console writes SQL with its own copy of the list: both must stay equal.
func TestReservedWordsMatchTheConsole(t *testing.T) {
	src, err := os.ReadFile("../../web/src/lib/sqlIdent.ts")
	require.NoError(t, err)
	list := regexp.MustCompile(`(?s)new Set\((.*?)\.split`).FindStringSubmatch(string(src))
	require.NotNil(t, list)
	var console []string
	for _, part := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(list[1], -1) {
		console = append(console, strings.Fields(part[1])...)
	}
	var own []string
	for word := range reservedWords {
		own = append(own, word)
	}
	slices.Sort(console)
	slices.Sort(own)
	require.Equal(t, own, console)
}
