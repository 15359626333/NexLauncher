//go:build !full

// Package ui 在 net 版中不含内置图形界面（为压缩体积），
// 该构建仍提供完整命令行能力，界面相关请求会给出明确指引。
package ui

import (
	"context"

	"nexlauncher/config"
	"nexlauncher/task"
)

// Serve 在 net 版中不可用。
func Serve(ctx context.Context, env *config.Env, tm *task.Manager, ver, mode string, open bool) error {
	_ = ctx
	_ = env
	_ = tm
	_ = open
	return errUnavailable(mode, ver)
}
