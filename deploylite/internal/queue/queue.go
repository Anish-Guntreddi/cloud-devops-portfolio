// Package queue is a buffered job channel with a single worker goroutine that
// processes build+deploy jobs sequentially. The worker runs Builder.Build, then
// Deployer.Deploy, updating the store and log bus throughout and gating
// promotion on a passing health check.
package queue

import (
	"context"
	"fmt"
	"time"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/builder"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/deployer"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/store"
)

// Job is a unit of work: build app@commit then deploy it.
type Job struct {
	App      string
	Commit   string
	BuildID  int64
	DeployID int64
	// EnvOverride is merged over the app's stored env for this deploy only.
	EnvOverride map[string]string
	// RollbackImage, when set, skips the build step and deploys this image
	// directly (used by rollback). Version is taken from RollbackVersion.
	RollbackImage   string
	RollbackVersion string
}

// LogSink receives log lines.
type LogSink interface {
	AppendLine(ctx context.Context, buildID int64, line string)
}

// Store is the subset of the status store the worker needs. *store.Store
// satisfies it; tests inject a fake.
type Store interface {
	GetApp(ctx context.Context, name string) (store.App, error)
	SetBuildStatus(ctx context.Context, id int64, status string) error
	SetBuildImage(ctx context.Context, id int64, imageTag string) error
	SetDeployStatus(ctx context.Context, id int64, status string) error
	GetDeploy(ctx context.Context, id int64) (store.Deploy, error)
	UpdateDeploy(ctx context.Context, d store.Deploy) error
	PromoteLive(ctx context.Context, app string, newID int64) (prev store.Deploy, hadPrev bool, err error)
}

// Queue owns the channel and worker.
type Queue struct {
	ch       chan Job
	store    Store
	builder  builder.Builder
	deployer deployer.Deployer
	logs     LogSink
}

// New constructs a Queue with a buffered channel of size buffer.
func New(buffer int, st Store, b builder.Builder, d deployer.Deployer, logs LogSink) *Queue {
	if buffer <= 0 {
		buffer = 64
	}
	return &Queue{
		ch:       make(chan Job, buffer),
		store:    st,
		builder:  b,
		deployer: d,
		logs:     logs,
	}
}

// Enqueue submits a job. It returns an error if the queue is full.
func (q *Queue) Enqueue(job Job) error {
	select {
	case q.ch <- job:
		return nil
	default:
		return fmt.Errorf("queue full")
	}
}

// Run processes jobs until ctx is cancelled. Intended to run in its own
// goroutine.
func (q *Queue) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-q.ch:
			q.process(ctx, job)
		}
	}
}

func (q *Queue) process(ctx context.Context, job Job) {
	app, err := q.store.GetApp(ctx, job.App)
	if err != nil {
		q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> unknown app %q: %v", job.App, err))
		q.fail(ctx, job)
		return
	}

	imageTag := job.RollbackImage
	version := job.RollbackVersion

	if imageTag == "" {
		// Normal path: build first.
		_ = q.store.SetBuildStatus(ctx, job.BuildID, store.StatusBuilding)
		tag, berr := q.builder.Build(ctx, builder.Job{
			BuildID:      job.BuildID,
			App:          app.Name,
			Commit:       job.Commit,
			BuildContext: app.BuildContext,
		})
		if berr != nil {
			_ = q.store.SetBuildStatus(ctx, job.BuildID, store.StatusFailed)
			q.fail(ctx, job)
			return
		}
		imageTag = tag
		version = job.Commit
		_ = q.store.SetBuildImage(ctx, job.BuildID, imageTag)
		_ = q.store.SetBuildStatus(ctx, job.BuildID, store.StatusSuccess)
	} else {
		// Rollback path: there is no real build, mark the placeholder build done.
		_ = q.store.SetBuildImage(ctx, job.BuildID, imageTag)
		_ = q.store.SetBuildStatus(ctx, job.BuildID, store.StatusSuccess)
		q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> rollback: redeploying existing image %s (version=%s)", imageTag, version))
	}

	// Merge env: app defaults overlaid with per-deploy overrides.
	env := map[string]string{}
	for k, v := range app.Env {
		env[k] = v
	}
	for k, v := range job.EnvOverride {
		env[k] = v
	}

	_ = q.store.SetDeployStatus(ctx, job.DeployID, store.StatusDeploying)

	res, derr := q.deployer.Deploy(ctx, job.BuildID, app.Name, imageTag, version, app.ContainerPort, env)
	if derr != nil {
		// Deploy failed health gate: mark failed, do NOT promote, leave the
		// previous live deploy untouched.
		_ = q.store.SetDeployStatus(ctx, job.DeployID, store.StatusFailed)
		q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> deploy %d failed: %v", job.DeployID, derr))
		return
	}

	// Persist container details and promote to live atomically.
	d, _ := q.store.GetDeploy(ctx, job.DeployID)
	d.ContainerID = res.ContainerID
	d.HostPort = res.HostPort
	d.ImageTag = imageTag
	d.Version = version
	d.Status = store.StatusDeploying
	_ = q.store.UpdateDeploy(ctx, d)

	prev, hadPrev, perr := q.store.PromoteLive(ctx, app.Name, job.DeployID)
	if perr != nil {
		q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> promotion bookkeeping failed: %v", perr))
		_ = q.store.SetDeployStatus(ctx, job.DeployID, store.StatusFailed)
		_ = q.deployer.Stop(ctx, res.ContainerID)
		return
	}

	q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> deploy %d is now LIVE (version=%s)", job.DeployID, version))

	if hadPrev && prev.ContainerID != "" {
		// Swap: stop the previously live container now that the new one serves.
		stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := q.deployer.Stop(stopCtx, prev.ContainerID); err != nil {
			q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> warning: could not stop previous container %s: %v", prev.ContainerID, err))
		} else {
			q.logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> stopped previous live container for %s", app.Name))
		}
	}
}

func (q *Queue) fail(ctx context.Context, job Job) {
	if job.DeployID != 0 {
		_ = q.store.SetDeployStatus(ctx, job.DeployID, store.StatusFailed)
	}
}
