// Package version 保存构建期注入的版本信息（-ldflags -X）。
package version

var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

// String 返回 "版本 (commit, date)"。
func String() string { return Version + " (" + Commit + ", " + Date + ")" }
