package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewCommandBuildsFreshConfigAndBlobTrees(t *testing.T) {
	for range 2 {
		root := NewCommand()
		names := make([]string, 0, len(root.Commands()))
		for _, command := range root.Commands() {
			names = append(names, command.Name())
		}
		sort.Strings(names)
		assert.Equal(t, []string{"blob", "config"}, names)
		config, _, err := root.Find([]string{"config", "list"})
		require.NoError(t, err)
		assert.Equal(t, "list", config.Name())
		blob, _, err := root.Find([]string{"blob", "verify"})
		require.NoError(t, err)
		assert.Equal(t, "verify", blob.Name())
	}
}

func TestConfigRecursiveBackupRestoreAndConvert(t *testing.T) {
	source := t.TempDir()
	restored := t.TempDir()
	converted := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup.jsonl")
	rootValue := filepath.Join(t.TempDir(), "root.json")
	childValue := filepath.Join(t.TempDir(), "child.json")
	require.NoError(t, os.WriteFile(rootValue, []byte(`{"level":"root"}`), 0o600))
	require.NoError(t, os.WriteFile(childValue, []byte(`{"level":"child"}`), 0o600))

	runEnstoreCommand(t,
		"config", "put", "root",
		"--input="+rootValue,
		"--src-config-store=directory:json",
		"--src-config-store-directory-path="+source,
		"--src-app=app",
		"--src-namespace=tree",
	)
	runEnstoreCommand(t,
		"config", "put", "child",
		"--input="+childValue,
		"--src-config-store=directory:json",
		"--src-config-store-directory-path="+source,
		"--src-app=app",
		"--src-namespace=tree",
		"--src-namespace=branch",
	)

	runEnstoreCommand(t,
		"config", "backup",
		"--recursive",
		"--output="+backup,
		"--src-config-store=directory:json",
		"--src-config-store-directory-path="+source,
		"--src-app=app",
		"--src-namespace=tree",
	)
	backupData, err := os.ReadFile(backup)
	require.NoError(t, err)
	assert.Len(t, bytes.Split(bytes.TrimSpace(backupData), []byte("\n")), 2)

	runEnstoreCommand(t,
		"config", "restore",
		"--input="+backup,
		"--dst-config-store=directory:json",
		"--dst-config-store-directory-path="+restored,
		"--dst-app=restored",
	)
	assertConfigValue(t, restored, "restored", []string{"tree"}, "root", "root")
	assertConfigValue(t, restored, "restored", []string{"tree", "branch"}, "child", "child")

	runEnstoreCommand(t,
		"config", "convert",
		"--recursive",
		"--src-config-store=directory:json",
		"--src-config-store-directory-path="+source,
		"--src-app=app",
		"--src-namespace=tree",
		"--dst-config-store=directory:json",
		"--dst-config-store-directory-path="+converted,
		"--dst-app=converted",
		"--dst-namespace=copy",
	)
	assertConfigValue(t, converted, "converted", []string{"copy"}, "root", "root")
	assertConfigValue(t, converted, "converted", []string{"copy", "branch"}, "child", "child")
}

func runEnstoreCommand(t *testing.T, args ...string) {
	t.Helper()
	command, state := newCommand()
	var output bytes.Buffer
	var stderr bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&stderr)
	command.SetArgs(args)
	err := command.Execute()
	require.NoError(t, errors.Join(err, state.shutdown()), "stderr: %s", stderr.String())
}

func assertConfigValue(
	t *testing.T,
	directory string,
	app string,
	namespace []string,
	key string,
	level string,
) {
	t.Helper()
	output := filepath.Join(t.TempDir(), key+".json")
	args := []string{
		"config", "get", key,
		"--output=" + output,
		"--src-config-store=directory:json",
		"--src-config-store-directory-path=" + directory,
		"--src-app=" + app,
	}
	for _, component := range namespace {
		args = append(args, "--src-namespace="+component)
	}
	runEnstoreCommand(t, args...)
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.JSONEq(t, `{"level":"`+level+`"}`, string(data))
}
