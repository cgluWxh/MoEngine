// Package appctx 是 gateway 交给 /_moe/v1 等平台接口的请求上下文，单独成包以避免循环依赖。
package appctx

import (
	"moengine/core/internal/access"
	"moengine/core/internal/apps"
	"moengine/core/internal/identity"
)

// Call 描述一次已经通过访问检查的 App 请求。
type Call struct {
	App      *apps.App
	Identity identity.Identity
	Role     access.Role
	// Internal 表示来自 App 后端的内部接口调用：可以读写 app 作用域和任意用户的 user 作用域（由 user_id 指定）。
	Internal bool
}
