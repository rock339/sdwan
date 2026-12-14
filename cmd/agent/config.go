package main

// Config 是 agent 进程的启动配置，字段沿用 candy 的配置键语义。
type Config struct {
	Name        string
	Tun         string
	MTU         int
	STUN        []string
	Discovery   []string
	Connections int
	Port        int
	LocalHost   string
	Strict      bool
}

// loadConfig 解析命令行与配置文件，阶段 0 先以 panic 占位。
func loadConfig(args []string) (Config, error) { panic("not implemented") }
