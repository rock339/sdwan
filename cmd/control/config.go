package main

// Config 是 control 进程的启动配置。
type Config struct {
	// Listen 是控制通道与管理面的监听地址（默认 :443）。
	Listen string
	// Storage 是存储 DSN（默认 SQLite 文件）。
	Storage string
	// DevRelay 开启进程内中继，仅用于开发与演示。
	DevRelay bool
	// TLS 控制是否启用 TLS；证书与私钥由 Storage 目录提供。
	TLS bool
}

// loadConfig 解析命令行与配置文件，阶段 0 先以 panic 占位。
func loadConfig(args []string) (Config, error) { panic("not implemented") }
