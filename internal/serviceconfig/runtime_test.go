package serviceconfig

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestServiceSettings(t *testing.T) {
	domain.Set(domain.Retail)
	t.Chdir(t.TempDir())
	t.Setenv("RELAY_TIMEOUT", "12")
	t.Setenv("SQL_DSN", "private-connection")
	require.NoError(t, Start())
	fields := catalog(domain.Retail)
	require.False(t, fields["site.GroupRatio"].valid(`{"A":-1}`))
	require.False(t, fields["site.GroupGroupRatio"].valid(`{"A":{"B":null}}`))
	require.True(t, fields["site.GroupGroupRatio"].valid(`{"A":{"B":0}}`))
	current, err := Change("inspect", "", nil, nil)
	require.NoError(t, err)
	for key, value := range map[string]string{"SQL_DSN": "x", "INTERNAL_KEY_FILE": "x", "ORG_SQL_DSN": "x", "LD_PRELOAD": "x", "CONSUME_LOG_LANES": "0", "RELAY_TIMEOUT": "-1", "--log-dir": "../../other", "site.SMTPPort": "65536", "site.Price": "NaN", "site.MinTopUp": "-9"} {
		_, err = Change("save", current.Revision, map[string]*string{key: &value}, nil)
		require.Error(t, err, key)
	}
	secret := "private-fixture"
	saved, err := Change("save", current.Revision, map[string]*string{"RELAY_TIMEOUT": new("50"), "site.SMTPToken": &secret}, func(key, value string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, "saved", saved.Phase)
	require.Equal(t, "12", os.Getenv("RELAY_TIMEOUT"))
	raw, err := common.Marshal(saved)
	require.NoError(t, err)
	require.NotContains(t, string(raw), secret)
	require.NotContains(t, string(raw), "private-connection")
	path := filepath.Join(directory(), fileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(data), secret)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	_, err = Change("discard", current.Revision, nil, nil)
	require.Error(t, err)
	_, err = Change("restart", saved.Revision, nil, nil)
	require.NoError(t, err)
	require.NoError(t, Start())
	require.Equal(t, "50", os.Getenv("RELAY_TIMEOUT"))
	// Simulate a crash before readiness and re-injection of deployment values.
	t.Setenv("RELAY_TIMEOUT", "12")
	require.NoError(t, Start())
	require.Equal(t, "failed", running.Phase)
	require.Equal(t, "12", os.Getenv("RELAY_TIMEOUT"))
	_, err = Change("restart", running.Revision, nil, nil)
	require.NoError(t, err)
	require.NoError(t, Start())
	require.NoError(t, Ready())
	t.Setenv("RELAY_TIMEOUT", "12")
	require.NoError(t, Start())
	require.Equal(t, "50", os.Getenv("RELAY_TIMEOUT"))
	values := map[string]string{"SMTPToken": "file-value"}
	SiteOverrides(values)
	require.Equal(t, secret, values["SMTPToken"])
	require.True(t, OwnsSiteOption("SMTPToken"))
	require.False(t, OwnsSiteOption("SMTPServer"))
	reset, err := Change("save", running.Revision, map[string]*string{"site.SMTPToken": nil}, nil)
	require.NoError(t, err)
	_, err = Change("discard", reset.Revision, nil, nil)
	require.NoError(t, err)
	require.Nil(t, running.Draft)
	require.NoError(t, os.WriteFile(path, []byte("damaged"), 0600))
	require.Error(t, Start())
}
