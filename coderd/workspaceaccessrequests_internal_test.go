package coderd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNotificationReason(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		reason string
		want   string
	}{
		"Plain":     {"Build 42 is stuck.", "`Build 42 is stuck.`"},
		"Link":      {"See [the runbook](https://example.com/x).", "`See [the runbook](https://example.com/x).`"},
		"Image":     {"![logo](https://example.com/x.png)", "`![logo](https://example.com/x.png)`"},
		"Backticks": {"run `rm -rf` ``` now", "`run 'rm -rf' ''' now`"},
		"NewLines":  {"one\n\n# two\r\n\tthree", "`one # two three`"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, notificationReason(tc.reason))
		})
	}
}
