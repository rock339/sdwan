package main

// Config 是 relay 进程的启动配置。
type Config struct {
	// Listen 是中继监听地址（TLS/TCP 443）。
	Listen string
	// RegionID 是所属区域编号。
	RegionID uint32
	// Mesh 是同区其他中继的地址。
	Mesh []string
	// KeyFile 是中继身份密钥文件。
	KeyFile string
}

// loadConfig 解析命令行与配置文件，阶段 0 先以 panic 占位。
func loadConfig(args []string) (Config, error) { panic("not implemented") }
