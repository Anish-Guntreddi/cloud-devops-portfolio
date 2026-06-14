// Package builder turns a build job into a container image.
//
// The production implementation (DockerBuilder) shells out to `docker build`
// and streams its output line-by-line into the log bus so the UI can follow
// along in real time. A mock implementation lives in the tests.
package builder

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// Job is the input to a build.
type Job struct {
	// BuildID is the store build id, used to key log lines.
	BuildID int64
	// App is the application name.
	App string
	// Commit is the commit/version being built; also the image tag suffix.
	Commit string
	// BuildContext is the directory passed to `docker build`.
	BuildContext string
	// DockerHost optionally overrides DOCKER_HOST for the build invocation.
	DockerHost string
}

// LogSink receives build log lines.
type LogSink interface {
	AppendLine(ctx context.Context, buildID int64, line string)
}

// Builder builds an image for a job and returns the produced image tag.
type Builder interface {
	Build(ctx context.Context, job Job) (imageTag string, err error)
}

// DockerBuilder builds images by shelling out to the docker CLI.
type DockerBuilder struct {
	Logs LogSink
}

// NewDockerBuilder constructs a DockerBuilder.
func NewDockerBuilder(logs LogSink) *DockerBuilder { return &DockerBuilder{Logs: logs} }

// ImageTag returns the deterministic image tag for an app+commit.
func ImageTag(app, commit string) string {
	return fmt.Sprintf("%s:%s", app, commit)
}

// Build runs `docker build -t {app}:{commit} --build-arg VERSION={commit} {ctx}`,
// streaming combined stdout/stderr into the log bus. It returns the image tag.
func (d *DockerBuilder) Build(ctx context.Context, job Job) (string, error) {
	imageTag := ImageTag(job.App, job.Commit)
	d.Logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> building %s from %s", imageTag, job.BuildContext))

	args := []string{
		"build",
		"-t", imageTag,
		"--build-arg", "VERSION=" + job.Commit,
		job.BuildContext,
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	if job.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+job.DockerHost)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start docker build: %w", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go d.stream(ctx, job.BuildID, stdout, &wg)
	go d.stream(ctx, job.BuildID, stderr, &wg)
	wg.Wait()

	if err := cmd.Wait(); err != nil {
		d.Logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> build failed: %v", err))
		return "", fmt.Errorf("docker build: %w", err)
	}
	d.Logs.AppendLine(ctx, job.BuildID, fmt.Sprintf("==> build succeeded: %s", imageTag))
	return imageTag, nil
}

func (d *DockerBuilder) stream(ctx context.Context, buildID int64, r io.Reader, wg *sync.WaitGroup) {
	defer wg.Done()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		d.Logs.AppendLine(ctx, buildID, sc.Text())
	}
}
