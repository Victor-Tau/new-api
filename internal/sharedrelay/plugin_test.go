package sharedrelay

import (
	"bufio"
	"net/http"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/stretchr/testify/require"
)

func TestNativeEgressRejection(t *testing.T) {
	require.NoError(t, i18n.Init())
	f := setup(t, false, reply)
	const source = `export const meta = {apiVersion: 1, key: "local-egress", name: "Egress", version: "1.0.0", author: {name: "Test"}};
export function egress() { return {action: "reject", code: "local.stop", message: "Stopped"}; }`
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	old := request_plugin_setting.GetInstances()
	t.Cleanup(func() {
		request_plugin_setting.ApplyPublishedInstances(old)
		require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key))
	})
	request_plugin_setting.ApplyPublishedInstances(request_plugin_setting.Instances{{ID: "guard", Name: "Guard", Plugin: "local-egress", Enabled: true, Config: common.RawMessage("{}")}})
	f.snapshot.Channels[0].Execution = &publication.Execution{Setting: new(`{"request_plugins":["guard"]}`)}
	f.candidate.Protocol = string(types.RelayFormatOpenAI)
	f.body, err = common.Marshal(Request{
		Path:   "/v1/chat/completions",
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Group:  "vip", IngressGroup: "vip", Data: f.body,
	})
	require.NoError(t, err)
	f.candidate.Digest = Digest(f.body)
	exec := f.authorize(t)
	w := f.invoke(executePath, exec)
	require.Zero(t, f.calls.Load())
	require.Equal(t, http.StatusOK, w.Code)
	scanner := bufio.NewScanner(w.Body)
	var got frame
	require.True(t, scanner.Scan())
	require.NoError(t, common.Unmarshal(scanner.Bytes(), &got))
	require.NotNil(t, got.Audit, string(scanner.Bytes()))
	require.Len(t, got.Audit.Steps, 1)
	require.Equal(t, "guard", got.Audit.Steps[0].Instance)
	require.Equal(t, "egress", got.Audit.Steps[0].Stage)
	require.True(t, scanner.Scan())
	require.NoError(t, common.Unmarshal(scanner.Bytes(), &got))
	require.NotNil(t, got.Receipt)
	require.Equal(t, Declined, got.Receipt.Status)
	journal, err := os.ReadFile(f.s.journal.path(f.peer, exec.AttemptID))
	require.NoError(t, err)
	require.NotContains(t, string(journal), "guard")
	require.NotContains(t, string(journal), "private-prompt")
}
