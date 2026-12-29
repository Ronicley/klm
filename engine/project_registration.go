package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Resolve once so changing the default WSL distribution cannot redirect a saved project.
func resolveProjectPath(path string) (string, error) {
	if runtime.GOOS != "windows" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return path, nil
	}
	if strings.ContainsAny(path, "\\\x00\r\n") || len(path) > directoryPathBytes {
		return "", errors.New("Enter an absolute WSL path using forward slashes.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "--cd", "/", "--exec", "/usr/bin/wslpath", "-w", path)
	configureProcess(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("Could not resolve the folder. Check the default WSL distribution and path.")
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// Filesystem validation happens outside app.mu; callers revalidate their scope
// under the lock before choosing a restoration target and persisting anything.
func prepareProject(name, path, icon string) (Project, error) {
	name, ok := cleanLabel(name, 60)
	if !ok {
		return Project{}, errors.New("Project name must contain 1 to 60 characters.")
	}
	path, err := resolveProjectPath(path)
	if err != nil {
		return Project{}, err
	}
	folder, err := existingDirectory(path)
	if err != nil {
		return Project{}, err
	}
	if !validIcon(icon) {
		return Project{}, errors.New("Icon must be a PNG data URL, at most 128 KiB and 1024 by 1024 pixels.")
	}
	return Project{ID: newID(), Name: name, Folder: folder, Icon: icon, Folders: []string{}, ArchivedFolders: []string{}, Topics: []Topic{}}, nil
}

func sameProjectFolder(left, right string) bool {
	if left == right {
		return true
	}
	// WSL can have distinct projects whose names differ only by case.
	volume := strings.ToLower(filepath.VolumeName(left))
	return runtime.GOOS == "windows" && !strings.HasPrefix(volume, `\\wsl.localhost\`) &&
		!strings.HasPrefix(volume, `\\wsl$\`) && strings.EqualFold(left, right)
}

// Caller holds app.mu. Restoration keeps identity and visual folders; sessions
// and history remain untouched, as in the existing manual registration flow.
func (a *app) registerProjectLocked(p Project, previous *Project) (Project, error) {
	if a.store != nil {
		id := ""
		if previous != nil {
			id = previous.ID
		}
		result, _, err := a.registerSQLProjectLocked(a.ctx, p, false, id)
		return result, err
	}
	if previous != nil {
		p.ID, p.Folders, p.ArchivedFolders = previous.ID, previous.Folders, previous.ArchivedFolders
		p.Topics = previous.Topics
		p.TopicOrder = previous.TopicOrder
	}
	if err := a.commitLocked(func(d *diskState) {
		if previous := d.project(p.ID); previous != nil {
			*previous = p
		} else {
			d.Projects = append(d.Projects, p)
		}
	}); err != nil {
		return Project{}, err
	}
	return p, nil
}

// Caller holds app.mu across both duplicate detection and registration. Unlike
// manual registration, the general tool never edits an active matching project.
func (a *app) addProjectLocked(p Project) (Project, string, error) {
	if a.store != nil {
		return a.registerSQLProjectLocked(a.ctx, p, true, "")
	}
	var previous *Project
	ids := []string{}
	for i := range a.state.Projects {
		candidate := &a.state.Projects[i]
		if sameProjectFolder(filepath.Clean(candidate.Folder), p.Folder) {
			previous = candidate
			ids = append(ids, candidate.ID)
		}
	}
	if len(ids) > 1 {
		return Project{}, "", fmt.Errorf("Multiple registered projects match this path (project IDs: %s). Resolve the conflicting registrations before adding this path; no project was changed.", strings.Join(ids, ", "))
	}
	if previous != nil && !previous.Removed {
		return *previous, "existing", nil
	}
	outcome := "created"
	if previous != nil {
		outcome = "restored"
	}
	registered, err := a.registerProjectLocked(p, previous)
	if err != nil {
		return Project{}, "", err
	}
	return registered, outcome, nil
}
