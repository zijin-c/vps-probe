package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/nezhahq/agent/model"
	pb "github.com/nezhahq/agent/proto"
)

func execTask(t *testing.T, cmd string, args ...string) *pb.Task {
	t.Helper()
	body, err := json.Marshal(model.ExecRequest{Cmd: cmd, Args: args, TimeoutSeconds: 10})
	if err != nil {
		t.Fatal(err)
	}
	return &pb.Task{Id: 7, Type: model.TaskTypeExec, Data: string(body)}
}

func decodeExec(t *testing.T, result *pb.TaskResult) model.ExecResult {
	t.Helper()
	if result == nil {
		t.Fatal("exec task must always be answered, got nil result")
	}
	var res model.ExecResult
	if err := json.Unmarshal([]byte(result.GetData()), &res); err != nil {
		t.Fatalf("decode exec result %q: %v", result.GetData(), err)
	}
	return res
}

func TestExecRefusedUnlessEnableCommand(t *testing.T) {
	cases := map[string]*model.AgentConfig{
		"default":           {},
		"disable overrides": {EnableCommand: true, DisableCommandExecute: true},
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			res := decodeExec(t, doTaskWithSnapshot(context.Background(), config, execTask(t, "echo", "hi")))
			if res.Error == "" || !strings.Contains(res.Error, "enable_command") {
				t.Fatalf("want refusal mentioning enable_command, got %+v", res)
			}
		})
	}
}

func TestExecRunsWhenEnableCommand(t *testing.T) {
	task := execTask(t, "sh", "-c", "echo hi")
	if runtime.GOOS == "windows" {
		task = execTask(t, "cmd", "/c", "echo hi")
	}
	res := decodeExec(t, doTaskWithSnapshot(context.Background(), &model.AgentConfig{EnableCommand: true}, task))
	if res.Error != "" || res.ExitCode != 0 || !strings.Contains(res.Stdout, "hi") {
		t.Fatalf("want successful echo, got %+v", res)
	}
}

func TestOtherRemoteControlStillRefused(t *testing.T) {
	config := &model.AgentConfig{EnableCommand: true}
	for _, taskType := range []uint64{
		model.TaskTypeCommand, model.TaskTypeTerminalGRPC, model.TaskTypeFM, model.TaskTypeNAT,
		model.TaskTypeApplyConfig, model.TaskTypeReportConfig, model.TaskTypeUpgrade,
		model.TaskTypeFsWrite, model.TaskTypeFsRead, model.TaskTypeFsDelete, model.TaskTypeFsTransfer,
	} {
		if result := doTaskWithSnapshot(context.Background(), config, &pb.Task{Type: taskType}); result != nil {
			t.Fatalf("task type %d must stay refused, got %+v", taskType, result)
		}
	}
}
