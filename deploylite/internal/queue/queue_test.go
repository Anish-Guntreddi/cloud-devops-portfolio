package queue

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/builder"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/deployer"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/store"
)

// --- fakes ---

type fakeLogs struct {
	mu    sync.Mutex
	lines []string
}

func (f *fakeLogs) AppendLine(_ context.Context, _ int64, line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
}

type fakeBuilder struct {
	tag string
	err error
}

func (f *fakeBuilder) Build(_ context.Context, job builder.Job) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if f.tag != "" {
		return f.tag, nil
	}
	return builder.ImageTag(job.App, job.Commit), nil
}

type fakeDeployer struct {
	mu         sync.Mutex
	deployErr  error
	stopped    []string
	deployed   []string
	nextPort   int
	nextContID string
}

func (f *fakeDeployer) Deploy(_ context.Context, _ int64, _, imageTag, _ string, _ int, env map[string]string) (deployer.DeployResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if env["FAIL_HEALTH"] == "true" || f.deployErr != nil {
		err := f.deployErr
		if err == nil {
			err = errors.New("health check failed")
		}
		return deployer.DeployResult{}, err
	}
	f.deployed = append(f.deployed, imageTag)
	port := f.nextPort
	if port == 0 {
		port = 40000 + len(f.deployed)
	}
	cid := f.nextContID
	if cid == "" {
		cid = "cont-" + imageTag
	}
	return deployer.DeployResult{ContainerID: cid, HostPort: port}, nil
}

func (f *fakeDeployer) Stop(_ context.Context, containerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, containerID)
	return nil
}

// fakeStore is an in-memory Store implementation for the worker.
type fakeStore struct {
	mu       sync.Mutex
	app      store.App
	builds   map[int64]*store.Build
	deploys  map[int64]*store.Deploy
	liveByID map[string]int64 // app -> live deploy id
}

func newFakeStore(app store.App) *fakeStore {
	return &fakeStore{
		app:      app,
		builds:   map[int64]*store.Build{},
		deploys:  map[int64]*store.Deploy{},
		liveByID: map[string]int64{},
	}
}

func (s *fakeStore) GetApp(_ context.Context, name string) (store.App, error) {
	if name != s.app.Name {
		return store.App{}, store.ErrNotFound
	}
	return s.app, nil
}

func (s *fakeStore) addBuild(id int64, app, commit string) {
	s.builds[id] = &store.Build{ID: id, App: app, Commit: commit, Status: store.StatusQueued}
}

func (s *fakeStore) addDeploy(d store.Deploy) {
	cp := d
	s.deploys[d.ID] = &cp
}

func (s *fakeStore) SetBuildStatus(_ context.Context, id int64, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.builds[id]; b != nil {
		b.Status = status
	}
	return nil
}

func (s *fakeStore) SetBuildImage(_ context.Context, id int64, imageTag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.builds[id]; b != nil {
		b.ImageTag = imageTag
	}
	return nil
}

func (s *fakeStore) SetDeployStatus(_ context.Context, id int64, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.deploys[id]; d != nil {
		d.Status = status
	}
	return nil
}

func (s *fakeStore) GetDeploy(_ context.Context, id int64) (store.Deploy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.deploys[id]
	if d == nil {
		return store.Deploy{}, store.ErrNotFound
	}
	return *d, nil
}

func (s *fakeStore) UpdateDeploy(_ context.Context, d store.Deploy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.deploys[d.ID]; cur != nil {
		cur.ContainerID = d.ContainerID
		cur.HostPort = d.HostPort
		cur.ImageTag = d.ImageTag
		cur.Version = d.Version
		cur.Status = d.Status
	}
	return nil
}

func (s *fakeStore) PromoteLive(_ context.Context, app string, newID int64) (store.Deploy, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var prev store.Deploy
	hadPrev := false
	if pid, ok := s.liveByID[app]; ok && pid != newID {
		if pd := s.deploys[pid]; pd != nil {
			pd.Status = store.StatusSuperseded
			prev = *pd
			hadPrev = true
		}
	}
	if nd := s.deploys[newID]; nd != nil {
		nd.Status = store.StatusLive
	}
	s.liveByID[app] = newID
	return prev, hadPrev, nil
}

func (s *fakeStore) deploy(id int64) store.Deploy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.deploys[id]
}

// --- tests ---

func newApp() store.App {
	return store.App{Name: "sample", BuildContext: "/tmp/sample", ContainerPort: 8000, Env: map[string]string{}}
}

func TestGoodDeployIsPromotedLive(t *testing.T) {
	st := newFakeStore(newApp())
	st.addBuild(1, "sample", "v1")
	st.addDeploy(store.Deploy{ID: 1, App: "sample", BuildID: 1, Version: "v1", Status: store.StatusQueued})

	q := New(8, st, &fakeBuilder{}, &fakeDeployer{}, &fakeLogs{})
	q.process(context.Background(), Job{App: "sample", Commit: "v1", BuildID: 1, DeployID: 1})

	d := st.deploy(1)
	if d.Status != store.StatusLive {
		t.Fatalf("expected deploy live, got %q", d.Status)
	}
	if st.builds[1].Status != store.StatusSuccess {
		t.Fatalf("expected build success, got %q", st.builds[1].Status)
	}
}

func TestBadDeployIsNotPromoted(t *testing.T) {
	st := newFakeStore(newApp())
	// First a good v1 deploy, promoted live.
	st.addBuild(1, "sample", "v1")
	st.addDeploy(store.Deploy{ID: 1, App: "sample", BuildID: 1, Version: "v1", Status: store.StatusQueued})
	dep := &fakeDeployer{}
	q := New(8, st, &fakeBuilder{}, dep, &fakeLogs{})
	q.process(context.Background(), Job{App: "sample", Commit: "v1", BuildID: 1, DeployID: 1})

	if got := st.deploy(1).Status; got != store.StatusLive {
		t.Fatalf("v1 should be live, got %q", got)
	}
	v1ContainerStops := len(dep.stopped)

	// Now a bad v2 deploy that fails health.
	st.addBuild(2, "sample", "v2")
	st.addDeploy(store.Deploy{ID: 2, App: "sample", BuildID: 2, Version: "v2", Status: store.StatusQueued})
	q.process(context.Background(), Job{
		App: "sample", Commit: "v2", BuildID: 2, DeployID: 2,
		EnvOverride: map[string]string{"FAIL_HEALTH": "true"},
	})

	if got := st.deploy(2).Status; got != store.StatusFailed {
		t.Fatalf("v2 should be failed, got %q", got)
	}
	// v1 must still be live (not promoted, not superseded).
	if got := st.deploy(1).Status; got != store.StatusLive {
		t.Fatalf("v1 should remain live after bad v2, got %q", got)
	}
	if st.liveByID["sample"] != 1 {
		t.Fatalf("live pointer should still be v1 (deploy 1), got %d", st.liveByID["sample"])
	}
	// The previous (v1) container must not have been stopped by the failed deploy.
	if len(dep.stopped) != v1ContainerStops {
		t.Fatalf("failed deploy must not stop the previous live container; stops went %d -> %d", v1ContainerStops, len(dep.stopped))
	}
}

func TestSwapStopsPreviousContainer(t *testing.T) {
	st := newFakeStore(newApp())
	st.addBuild(1, "sample", "v1")
	st.addDeploy(store.Deploy{ID: 1, App: "sample", BuildID: 1, Version: "v1", Status: store.StatusQueued})
	dep := &fakeDeployer{}
	q := New(8, st, &fakeBuilder{}, dep, &fakeLogs{})
	q.process(context.Background(), Job{App: "sample", Commit: "v1", BuildID: 1, DeployID: 1})

	prevContainer := st.deploy(1).ContainerID

	st.addBuild(2, "sample", "v2")
	st.addDeploy(store.Deploy{ID: 2, App: "sample", BuildID: 2, Version: "v2", Status: store.StatusQueued})
	q.process(context.Background(), Job{App: "sample", Commit: "v2", BuildID: 2, DeployID: 2})

	if got := st.deploy(2).Status; got != store.StatusLive {
		t.Fatalf("v2 should be live, got %q", got)
	}
	if got := st.deploy(1).Status; got != store.StatusSuperseded {
		t.Fatalf("v1 should be superseded, got %q", got)
	}
	found := false
	for _, c := range dep.stopped {
		if c == prevContainer {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected previous container %q to be stopped, stopped=%v", prevContainer, dep.stopped)
	}
}

func TestBuildFailureMarksDeployFailed(t *testing.T) {
	st := newFakeStore(newApp())
	st.addBuild(1, "sample", "v1")
	st.addDeploy(store.Deploy{ID: 1, App: "sample", BuildID: 1, Version: "v1", Status: store.StatusQueued})
	q := New(8, st, &fakeBuilder{err: errors.New("boom")}, &fakeDeployer{}, &fakeLogs{})
	q.process(context.Background(), Job{App: "sample", Commit: "v1", BuildID: 1, DeployID: 1})

	if st.builds[1].Status != store.StatusFailed {
		t.Fatalf("expected build failed, got %q", st.builds[1].Status)
	}
	if got := st.deploy(1).Status; got != store.StatusFailed {
		t.Fatalf("expected deploy failed, got %q", got)
	}
}

func TestRollbackPathSkipsBuildAndDeploysImage(t *testing.T) {
	st := newFakeStore(newApp())
	st.addBuild(1, "sample", "v1")
	st.addDeploy(store.Deploy{ID: 1, App: "sample", BuildID: 1, ImageTag: "sample:v1", Version: "v1", Status: store.StatusQueued})
	dep := &fakeDeployer{}
	// A builder that would fail if called — proving rollback skips it.
	bld := &fakeBuilder{err: errors.New("builder must not run on rollback")}
	q := New(8, st, bld, dep, &fakeLogs{})
	q.process(context.Background(), Job{
		App: "sample", Commit: "v1", BuildID: 1, DeployID: 1,
		RollbackImage: "sample:v1", RollbackVersion: "v1",
	})

	if got := st.deploy(1).Status; got != store.StatusLive {
		t.Fatalf("rollback deploy should be live, got %q", got)
	}
	if len(dep.deployed) != 1 || dep.deployed[0] != "sample:v1" {
		t.Fatalf("expected sample:v1 deployed, got %v", dep.deployed)
	}
}
