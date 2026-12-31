package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestHistoricalMediaLinksAreNotServed(t *testing.T) {
	for _, raw := range []string{"https://old.example/video.mp4", "/v1/videos/abc/content", "/tenant/v1/tasks/abc/artifacts/clip/content?access=private", "data:video/mp4;base64,AAAA"} {
		task := &model.Task{Status: model.TaskStatusSuccess, FailReason: raw}
		require.Empty(t, historicalTaskDTO(task).FailReason)
		require.Equal(t, raw, task.FailReason)
	}
	require.Equal(t, "upstream failed", historicalTaskFailure(&model.Task{Status: model.TaskStatusFailure, FailReason: "upstream failed"}))
}
