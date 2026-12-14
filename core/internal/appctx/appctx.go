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
}
