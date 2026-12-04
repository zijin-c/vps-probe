package main

import (
	"context"

	"github.com/nezhahq/agent/model"
	pb "github.com/nezhahq/agent/proto"
)

func receiveTasksDaemon(tasks *requestTaskSession, session *connectionSession) {
	execution := agentTaskExecution{
		parent:  tasks.Context(),
		session: session,
		send:    tasks.Send,
		cancel:  func() { session.signalExit(context.Canceled) },
	}
	for {
		task, err := tasks.Recv()
		if err != nil {
			printf("receiveTasks exit: %v", err)
			session.signalExit(err)
			return
		}
		execution.dispatch(task)
	}
}

func dispatchAgentTask(task *pb.Task, send func(*pb.TaskResult) error, cancel context.CancelFunc) {
	agentTaskExecution{
		parent: context.Background(),
		send:   send,
		cancel: cancel,
	}.dispatch(task)
}

type agentTaskRunner func(context.Context, *model.AgentConfig, *pb.Task) *pb.TaskResult

type agentTaskExecution struct {
	parent     context.Context
	session    *connectionSession
	send       func(*pb.TaskResult) error
	cancel     context.CancelFunc
	runTask    agentTaskRunner
	onTaskExit func()
}

// isReadOnlyTask 列出本分支 Agent 唯一会执行的任务类型（只读探测）。
// 远程命令、终端、文件管理、NAT、远程升级、远程改配置/读配置、服务器迁移、
// MCP exec/fs 等能力在这里被硬性拒绝，面板无论下发什么都不会执行；
// 这些 handler 不再被引用，链接器也会把它们从二进制中剔除。
func isReadOnlyTask(taskType uint64) bool {
	switch taskType {
	case model.TaskTypeHTTPGet, model.TaskTypeICMPPing, model.TaskTypeTCPPing, model.TaskTypeKeepalive:
		return true
	}
	return false
}

// isAllowedTask 在只读探测之外，额外放行一次性命令（TaskTypeExec）。
// 命令任务总会被接收并回包：本机未开启 enable_command 时回一个明确的拒绝，
// 让面板立即拿到结果而不是等到超时。终端、文件管理、NAT、远程改配置、
// 远程升级等仍然硬性拒绝。
func isAllowedTask(taskType uint64) bool {
	return isReadOnlyTask(taskType) || taskType == model.TaskTypeExec
}

// commandAllowed 要求本机配置显式 enable_command: true，且未设置 disable_command_execute。
// 该开关只能在被控机本地修改：远程读/改 Agent 配置的任务依旧被拒绝，面板无法替你打开。
func commandAllowed(config *model.AgentConfig) bool {
	return config != nil && config.EnableCommand && !config.DisableCommandExecute
}

func (e agentTaskExecution) dispatch(task *pb.Task) {
	if !isAllowedTask(task.GetType()) {
		printf("只读模式，拒绝任务类型: %d", task.GetType())
		return
	}
	config := loadRuntimeConfig()
	go e.runAgentTask(e.parent, config, task)
}

func (e agentTaskExecution) runAgentTask(
	taskContext context.Context,
	config *model.AgentConfig,
	task *pb.Task,
) {
	if e.onTaskExit != nil {
		defer e.onTaskExit()
	}
	defer func() {
		if err := recover(); err != nil {
			println("task panic", task, err)
		}
	}()
	runTask := e.runTask
	if runTask == nil {
		runTask = doTaskWithSnapshot
	}
	result := runTask(taskContext, config, task)
	if result == nil {
		return
	}
	if err := e.send(result); err != nil {
		printf("send task result exit: %v", err)
		e.cancel()
	}
}

func doTask(task *pb.Task) *pb.TaskResult {
	return doTaskWithSnapshot(context.Background(), loadRuntimeConfig(), task)
}

func doTaskWithContext(parent context.Context, task *pb.Task) *pb.TaskResult {
	return doTaskWithSnapshot(parent, loadRuntimeConfig(), task)
}

func doTaskWithSnapshot(
	parent context.Context,
	config *model.AgentConfig,
	task *pb.Task,
) *pb.TaskResult {
	_ = parent
	if !isAllowedTask(task.GetType()) {
		printf("只读模式，拒绝任务类型: %d", task.GetType())
		return nil
	}
	result := &pb.TaskResult{Id: task.GetId(), Type: task.GetType()}
	gates := taskFeatureGatesFrom(config)
	switch task.GetType() {
	case model.TaskTypeExec:
		if !commandAllowed(config) {
			mcpReply(result, model.ExecResult{ExitCode: -1, Error: "此 Agent 未开启命令执行：请在被控机 config.yml 中设置 enable_command: true 并重启 Agent"})
			return result
		}
		printf("执行面板下发的命令 (task %d)", task.GetId())
		handleExecTaskWithConfig(gates, task, result)
	case model.TaskTypeHTTPGet:
		handleHttpGetTaskWithConfig(gates, task, result)
	case model.TaskTypeICMPPing:
		handleIcmpPingTaskWithConfig(gates, task, result)
	case model.TaskTypeTCPPing:
		handleTcpPingTaskWithConfig(gates, task, result)
	case model.TaskTypeKeepalive:
	}
	return result
}
