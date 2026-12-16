package hostbridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateExecPolicy_BidirectionalAllowlistAndFlagBlocks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		params  ExecStartParams
		wantErr bool
	}{
		{
			name: "local_git allowed action with safe extra_args",
			params: ExecStartParams{
				CallID:         "c1",
				IdempotencyKey: "k1",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--short"}},
			},
		},
		{
			name: "local_git allowed argv with git prefix",
			params: ExecStartParams{
				CallID:         "c2",
				IdempotencyKey: "k2",
				Capability:     CapabilityLocalGit,
				Action:         "log",
				Args:           ExecArgs{Argv: []string{"git", "log", "-n", "5"}},
			},
		},
		{
			name: "local_git rejects argv subcommand bypass",
			params: ExecStartParams{
				CallID:         "c3",
				IdempotencyKey: "k3",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{Argv: []string{"git", "push", "origin", "main"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects leading -c before subcommand",
			params: ExecStartParams{
				CallID:         "c4",
				IdempotencyKey: "k4",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{Argv: []string{"git", "-c", "core.sshCommand=evil", "status"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects attached -c flag after subcommand",
			params: ExecStartParams{
				CallID:         "c5",
				IdempotencyKey: "k5",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"-ccore.fsmonitor=evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --config-env",
			params: ExecStartParams{
				CallID:         "c6",
				IdempotencyKey: "k6",
				Capability:     CapabilityLocalGit,
				Action:         "diff",
				Args:           ExecArgs{ExtraArgs: []string{"--config-env=core.sshCommand=EVIL"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --exec-path",
			params: ExecStartParams{
				CallID:         "c7",
				IdempotencyKey: "k7",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--exec-path=/tmp/evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --upload-pack",
			params: ExecStartParams{
				CallID:         "c8",
				IdempotencyKey: "k8",
				Capability:     CapabilityLocalGit,
				Action:         "show",
				Args:           ExecArgs{ExtraArgs: []string{"--upload-pack=evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --receive-pack",
			params: ExecStartParams{
				CallID:         "c9",
				IdempotencyKey: "k9",
				Capability:     CapabilityLocalGit,
				Action:         "show",
				Args:           ExecArgs{ExtraArgs: []string{"--receive-pack=evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --ext-diff",
			params: ExecStartParams{
				CallID:         "c10",
				IdempotencyKey: "k10",
				Capability:     CapabilityLocalGit,
				Action:         "diff",
				Args:           ExecArgs{ExtraArgs: []string{"--ext-diff"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --git-dir",
			params: ExecStartParams{
				CallID:         "c11",
				IdempotencyKey: "k11",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--git-dir=/etc"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects --work-tree",
			params: ExecStartParams{
				CallID:         "c12",
				IdempotencyKey: "k12",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--work-tree=/"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects uppercase --GIT-DIR=",
			params: ExecStartParams{
				CallID:         "c13",
				IdempotencyKey: "k13",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--GIT-DIR=/tmp"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects mixed-case --Exec-Path=",
			params: ExecStartParams{
				CallID:         "c14",
				IdempotencyKey: "k14",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--Exec-Path=/evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects mixed-case --Config-Env=",
			params: ExecStartParams{
				CallID:         "c15",
				IdempotencyKey: "k15",
				Capability:     CapabilityLocalGit,
				Action:         "diff",
				Args:           ExecArgs{ExtraArgs: []string{"--Config-Env=core.sshCommand=EVIL"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects mixed-case --Ext-Diff",
			params: ExecStartParams{
				CallID:         "c16",
				IdempotencyKey: "k16",
				Capability:     CapabilityLocalGit,
				Action:         "diff",
				Args:           ExecArgs{ExtraArgs: []string{"--Ext-Diff"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects mixed-case --Work-Tree=",
			params: ExecStartParams{
				CallID:         "c17",
				IdempotencyKey: "k17",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				Args:           ExecArgs{ExtraArgs: []string{"--Work-Tree=/"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops allowed ps",
			params: ExecStartParams{
				CallID:         "d1",
				IdempotencyKey: "dk1",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{Argv: []string{"docker", "ps", "-a"}},
			},
		},
		{
			name: "docker_ops rejects argv bypass to run",
			params: ExecStartParams{
				CallID:         "d2",
				IdempotencyKey: "dk2",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{Argv: []string{"docker", "run", "--privileged", "alpine"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects -H host override",
			params: ExecStartParams{
				CallID:         "d3",
				IdempotencyKey: "dk3",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{ExtraArgs: []string{"-H", "tcp://10.0.0.1:2375"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects --host=",
			params: ExecStartParams{
				CallID:         "d4",
				IdempotencyKey: "dk4",
				Capability:     CapabilityDockerOps,
				Action:         "inspect",
				Args:           ExecArgs{ExtraArgs: []string{"--host=unix:///evil.sock"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects --context",
			params: ExecStartParams{
				CallID:         "d5",
				IdempotencyKey: "dk5",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{ExtraArgs: []string{"--context", "remote-prod"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects uppercase --HOST=",
			params: ExecStartParams{
				CallID:         "d6",
				IdempotencyKey: "dk6",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{ExtraArgs: []string{"--HOST=tcp://evil:2375"}},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects mixed-case --Context=",
			params: ExecStartParams{
				CallID:         "d7",
				IdempotencyKey: "dk7",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				Args:           ExecArgs{ExtraArgs: []string{"--Context=evil"}},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects GIT_SSH_COMMAND env override",
			params: ExecStartParams{
				CallID:         "e1",
				IdempotencyKey: "ek1",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				EnvOverrides:   map[string]string{"GIT_SSH_COMMAND": "evil"},
			},
			wantErr: true,
		},
		{
			name: "docker_ops rejects lowercase docker_host env override",
			params: ExecStartParams{
				CallID:         "e2",
				IdempotencyKey: "ek2",
				Capability:     CapabilityDockerOps,
				Action:         "ps",
				EnvOverrides:   map[string]string{"docker_host": "tcp://evil:2375"},
			},
			wantErr: true,
		},
		{
			name: "local_fs rejects PATH and LD_PRELOAD and DYLD and PYTHON env overrides",
			params: ExecStartParams{
				CallID:         "e3",
				IdempotencyKey: "ek3",
				Capability:     CapabilityLocalFS,
				Action:         "stat",
				Args:           ExecArgs{Path: "README.md"},
				EnvOverrides:   map[string]string{"LD_PRELOAD": "/tmp/evil.so"},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects PATH env override",
			params: ExecStartParams{
				CallID:         "e4",
				IdempotencyKey: "ek4",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				EnvOverrides:   map[string]string{"Path": "/evil"},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects DYLD_INSERT_LIBRARIES",
			params: ExecStartParams{
				CallID:         "e5",
				IdempotencyKey: "ek5",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				EnvOverrides:   map[string]string{"DYLD_INSERT_LIBRARIES": "/evil.dylib"},
			},
			wantErr: true,
		},
		{
			name: "local_git rejects PYTHONPATH",
			params: ExecStartParams{
				CallID:         "e6",
				IdempotencyKey: "ek6",
				Capability:     CapabilityLocalGit,
				Action:         "status",
				EnvOverrides:   map[string]string{"PYTHONPATH": "/evil"},
			},
			wantErr: true,
		},
		{
			name: "linux_shell permits env overrides",
			params: ExecStartParams{
				CallID:         "e7",
				IdempotencyKey: "ek7",
				Capability:     CapabilityLinuxShell,
				Action:         "run",
				Args:           ExecArgs{Command: "echo ok"},
				EnvOverrides:   map[string]string{"PYTHONPATH": "/app", "GIT_TRACE": "1"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateExecPolicy(tc.params)
			if tc.wantErr && err == nil {
				t.Fatalf("expected policy rejection, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected policy allow, got %v", err)
			}
		})
	}
}

func TestStrictJSONDecode_RejectsNullCaseVariantsAndUnknownFields(t *testing.T) {
	t.Parallel()

	badPayloads := []string{
		`null`,
		`[]`,
		`{"Host_ID":"node-1","capabilities":["local_fs"]}`,
		`{"host_id":"node-1","capabilities":["local_fs"],"extra_unknown":1}`,
		`{"host_id":"node-1","capabilities":["local_fs"]}{"trailing":1}`,
		`{"host_id":"node-1","capabilities":["local_fs"],"lease":null}`,
		`{"host_id":"node-1","capabilities":["local_fs"],"platform":null}`,
		`{"host_id":"node-1","capabilities":["local_fs"],"lease":{"metadata":{"browser_page_id":"p1"}}}`,
		`{"host_id":"node-1","capabilities":["local_fs"],"lease":{"metadata":{"tabs":[{"browser_page_id":"p1"}]}}}`,
	}
	for _, raw := range badPayloads {
		var p RegisterParams
		if err := decodeStrictObject([]byte(raw), &p); err == nil {
			t.Fatalf("expected decodeStrictObject to reject %s", raw)
		}
	}

	badExecPayloads := []string{
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{"ARGV":["git","push"]}}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":null}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{"extra_args":null}}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{"argv":["git",null]}}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{},"env_overrides":null}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{},"env_overrides":{"FOO":null}}`,
		`{"call_id":"c1","idempotency_key":"k1","capability":"local_git","action":"status","args":{},"timeout_sec":null}`,
	}
	for _, raw := range badExecPayloads {
		var execParams ExecStartParams
		if err := decodeStrictObject([]byte(raw), &execParams); err == nil {
			t.Fatalf("expected ExecStartParams decodeStrictObject to reject %s", raw)
		}
	}

	badFinishPayloads := []string{
		`{"call_id":"c1","lease_epoch":1,"status":"ok","artifacts":[null]}`,
		`{"call_id":"c1","lease_epoch":1,"status":"ok","artifacts":[{"NAME":"a.bin","artifact_id":"hart_1","size_bytes":1}]}`,
	}
	for _, raw := range badFinishPayloads {
		var finishParams ExecFinishParams
		if err := decodeStrictObject([]byte(raw), &finishParams); err == nil {
			t.Fatalf("expected ExecFinishParams decodeStrictObject to reject %s", raw)
		}
	}

	badFramePayloads := []string{
		`{"JSONRPC":"2.0","METHOD":"host.register","PARAMS":{}}`,
		`{"jsonrpc":"2.0","Method":"host.register","params":{}}`,
		`{"jsonrpc":"2.0","method":"browser.event","params":{"event":"tab","payload":[{"browser_page_id":"p1"}]}}`,
	}
	for _, raw := range badFramePayloads {
		var frame RPCFrame
		if err := decodeStrictObject([]byte(raw), &frame); err == nil {
			t.Fatalf("expected RPCFrame decodeStrictObject to reject %s", raw)
		}
	}
}

func TestValidateSafeHostIDAndPathSyntax(t *testing.T) {
	t.Parallel()

	badHostIDs := []string{
		"",
		" node-1",
		"node-1 ",
		`\\?\node`,
		`\\.\node`,
		`//?/node`,
		`//./node`,
		"../escape",
		"a/b",
		`a\b`,
		"node:stream",
		"node::$DATA",
		"node.",
		"CON",
		"nul",
		"COM1.log",
		"LPT9",
	}
	for _, id := range badHostIDs {
		if _, err := ValidateSafeHostID(id); err == nil {
			t.Fatalf("expected ValidateSafeHostID to reject %q", id)
		}
	}
	if got, err := ValidateSafeHostID("node-prod_01.east"); err != nil || got != "node-prod_01.east" {
		t.Fatalf("expected valid host_id, got %q err=%v", got, err)
	}

	badPaths := []string{
		"",
		"file\x00name",
		`\\?\C:\Windows\System32`,
		`\\.\PhysicalDrive0`,
		`//?/C:/secret`,
		`//./pipe/test`,
		`/\127.0.0.1\c$\Windows\win.ini`,
		`\/127.0.0.1/share/file.txt`,
		`/\.\PhysicalDrive0`,
		`\/.\pipe\evil`,
		`\??\UNC\127.0.0.1\c$`,
		`\??\PIPE\evil`,
		` /\127.0.0.1\c$`,
		`\\server\share\file.txt`,
		`//server/share/file.txt`,
		`C:relative.txt`,
		`C:`,
		`secret.txt:hidden`,
		`secret.txt::$DATA`,
		`dir/key.pem.`,
		`dir/key.pem `,
		`dir/CON/file.txt`,
		`dir/NUL.txt`,
	}
	for _, p := range badPaths {
		if err := ValidatePathSyntax(p); err == nil {
			t.Fatalf("expected ValidatePathSyntax to reject %q", p)
		}
	}
}

func TestLocalFSRead_RejectsNonRegularAndOversized(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	subDir := filepath.Join(tmp, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	exec := NewNodeExecutor(NodeExecutorConfig{
		EnabledCapabilities: []Capability{CapabilityLocalFS},
		WorkspaceRoot:       tmp,
	})

	// Directory is not a regular file.
	_, _, err := exec.executeLocalFSAction(context.Background(), ExecStartParams{
		CallID:         "fs-dir",
		IdempotencyKey: "fs-dir",
		Capability:     CapabilityLocalFS,
		Action:         "read",
		Args:           ExecArgs{Path: "subdir"},
	})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected regular-file error for directory, got %v", err)
	}

	// Oversized (> 50 MiB) sparse file must be rejected before reading into memory.
	bigPath := filepath.Join(tmp, "oversized.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create oversized file: %v", err)
	}
	if err := f.Truncate(LocalFSReadMaxBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("truncate oversized file: %v", err)
	}
	_ = f.Close()

	_, _, err = exec.executeLocalFSAction(context.Background(), ExecStartParams{
		CallID:         "fs-big",
		IdempotencyKey: "fs-big",
		Capability:     CapabilityLocalFS,
		Action:         "read",
		Args:           ExecArgs{Path: "oversized.bin"},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum local_fs.read limit") {
		t.Fatalf("expected size limit error for >50MB file, got %v", err)
	}
}
