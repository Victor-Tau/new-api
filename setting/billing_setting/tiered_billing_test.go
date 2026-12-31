package billing_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSmokeTestExprRejectsRemovedUsageFunction(t *testing.T) {
	require.Error(t, SmokeTestExpr(`u("mode") == "std" ? 1 : 2`))
	require.NoError(t, SmokeTestExpr(`tier("base", p * 2 + c * 8)`))
}
