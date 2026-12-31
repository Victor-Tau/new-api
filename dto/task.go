package dto

import (
	"encoding/json"
)

type TaskDto struct {
	ID         int64           `json:"id"`
	CreatedAt  int64           `json:"created_at"`
	UpdatedAt  int64           `json:"updated_at"`
	TaskID     string          `json:"task_id"`
	Platform   string          `json:"platform"`
	UserId     int             `json:"user_id"`
	Group      string          `json:"group"`
	ChannelId  int             `json:"channel_id"`
	Quota      int             `json:"quota"`
	Action     string          `json:"action"`
	Status     string          `json:"status"`
	FailReason string          `json:"fail_reason"`
	SubmitTime int64           `json:"submit_time"`
	StartTime  int64           `json:"start_time"`
	FinishTime int64           `json:"finish_time"`
	Progress   string          `json:"progress"`
	Properties any             `json:"properties"`
	Username   string          `json:"username,omitempty"`
	Data       json.RawMessage `json:"data"`
	AdminInfo  *TaskAdminInfo  `json:"admin_info,omitempty"`
	RootInfo   *TaskRootInfo   `json:"root_info,omitempty"`
}

type TaskAdminInfo struct {
	RequestID   string `json:"request_id,omitempty"`
	RequestPath string `json:"request_path,omitempty"`
}

type TaskRootInfo struct {
	UpstreamTaskID string `json:"upstream_task_id,omitempty"`
}
