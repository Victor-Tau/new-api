package controller

import (
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// Old video tasks sometimes put a result or a signed proxy URL in
// fail_reason. Never offer a historical URL as a working media link.
func historicalTaskFailure(task *model.Task) string {
	if task.HasLegacyResultURL() {
		return ""
	}
	reason := task.PublicFailReason()
	if target, err := url.Parse(strings.TrimSpace(reason)); err == nil && isTaskMediaProxyPath(target.Path) {
		return ""
	}
	return reason
}

func isTaskMediaProxyPath(path string) bool {
	if i := strings.LastIndex(path, "/v1/"); i > 0 {
		path = path[i:]
	}
	if strings.HasPrefix(path, "/v1/videos/") && strings.HasSuffix(path, "/content") {
		return true
	}
	return strings.HasPrefix(path, "/v1/tasks/") &&
		strings.Contains(path, "/artifacts/") &&
		strings.HasSuffix(path, "/content")
}
