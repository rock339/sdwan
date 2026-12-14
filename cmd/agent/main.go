// Package main 是节点守护进程（agent）的入口。
package main

import "os"

func main() {
	cfg, err := loadConfig(os.Args[1:])
	if err != nil {
		panic(err)
	}
	if err := run(cfg); err != nil {
		panic(err)
	}
}

// run 是 agent 的启动流程，阶段 0 先以 panic 占位。
func run(cfg Config) error { panic("not implemented") }
