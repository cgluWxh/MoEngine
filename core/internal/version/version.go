// Package version 是 moe 和 moe-core 的版本号。发布时用
// -ldflags "-X moengine/core/internal/version.Version=v1.2.3" 写入；本地构建是 "dev"。
package version

// Version 是版本号（发布的是 git 标签，如 v1.2.3），不是发布构建时为 "dev"。
var Version = "dev"
