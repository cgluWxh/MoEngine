// Package appctx 是 gateway 交给 /_moe/v1 等平台接口的请求上下文，单独成包以避免循环依赖。
package appctx

import (
	"moengine/core/internal/access"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
)

// App 只传递数据 API 需要的标识和权限配置，不依赖平台进程管理器。
type App struct {
	ID       string
	Manifest *manifest.Manifest
}

// Call 描述一次已经通过访问检查的 App 请求。
type Call struct {
	App      App
	Identity identity.Identity
	Role     access.Role
	// Internal 表示来自 App 后端的内部接口调用：可以读写 app 作用域和任意用户的 user 作用域（由 user_id 指定）。
	Internal bool
	// StreamValid 在向长连接发送键名或主题前复核原身份和角色。
	StreamValid    func() bool
	DocumentEvents <-chan string // Optional Lite file invalidations for this stream only.
}
