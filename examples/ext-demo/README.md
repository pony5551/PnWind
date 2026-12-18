# PnWind 外部业务模块扩展接入示例（`examples/ext-demo`）

本示例演示下游业务项目如何以标准 Go Module 方式引入 `github.com/pony5551/PnWind`，零修改底座文件即可扩展自己的业务模块：

1. **显式组合模块**：`app.Use(sysauth.Module(), sysmgr.Module(), sysuser.Module(), todo.Module())`
2. **命名空间 SQL 迁移**：业务模块实现 `core.MigrationProvider`，通过 `embed.FS` 提供独立命名空间 `demo_todo` 的迁移脚本，与底座命名空间 `pnwind` 互不冲突。
3. **声明式防碰撞路由**：通过 `routers.RegisterController(..., routers.WithPermPrefix("m_demo_todo"))` 指定独立权限前缀。
4. **泛型分页助手**：使用 `utils.QueryPage[TodoItem]` 自动完成 `COUNT` 短路、页码归一与非空切片返回。
5. **类型安全扩展与多播事件**：使用 `core.RegisterExt` / `core.GetExt[T]` 共享模块接口，使用 `syscore/hooks.Default` 订阅管理员登录、会话吊销、用户/角色/配置变更事件。
6. **Schema 化分组配置注册**：在 `Module.Init` 中调用 `settings.Default.RegisterGroup(...)`，无需改前端底座源码即可在管理端「基础设置」自动呈现独立分组表单。

## 编译验证

在仓库根目录执行：

```sh
go build ./examples/ext-demo
```
