package store

import "time"

// Build / deploy status enums, stored as text in Postgres.
const (
	StatusQueued     = "queued"
	StatusBuilding   = "building"
	StatusDeploying  = "deploying"
	StatusSuccess    = "success"
	StatusLive       = "live"
	StatusFailed     = "failed"
	StatusSuperseded = "superseded"
	StatusStopped    = "stopped"
)

// App is a deployable application registered with DeployLite.
type App struct {
	Name          string            `json:"name"`
	BuildContext  string            `json:"build_context"`
	ContainerPort int               `json:"container_port"`
	Env           map[string]string `json:"env"`
}

// Build is a single build attempt for an app at a given commit.
type Build struct {
	ID         int64      `json:"id"`
	App        string     `json:"app"`
	Commit     string     `json:"commit"`
	ImageTag   string     `json:"image_tag"`
	Status     string     `json:"status"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Deploy is a single deploy attempt: a container running a built image.
type Deploy struct {
	ID          int64     `json:"id"`
	App         string    `json:"app"`
	BuildID     int64     `json:"build_id"`
	ImageTag    string    `json:"image_tag"`
	ContainerID string    `json:"container_id"`
	HostPort    int       `json:"host_port"`
	Version     string    `json:"version"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// LogLine is a single persisted build/deploy log line.
type LogLine struct {
	ID        int64     `json:"id"`
	BuildID   int64     `json:"build_id"`
	Line      string    `json:"line"`
	CreatedAt time.Time `json:"created_at"`
}
