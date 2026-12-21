# Scorecard 告警跟进

## [#102](https://github.com/songfei1983/open-ads/security/code-scanning/102) 依赖更新工具

旧配置在 `5e39cef` 移除。新 [Dependabot 配置](../../.github/dependabot.yml) 每周检查 5 个 Go 模块、2 个 npm 工程、GitHub Actions、4 个 Dockerfile 和部署用 Compose。忽略 Compose 本地构建的 open-ads-* 镜像。每个配置块限制 2 个常规更新 PR，Go 和 npm 的次版本与补丁更新分组，主版本单独审查。未启用自动合并。

本地已通过 SchemaStore dependabot-2.0 校验，并比对 Git 跟踪的清单目录。添加新模块或镜像时同步更新目录。合并后核对默认分支的 Dependabot 运行日志和 Scorecard 最新报告。历史 PR 的扫描记录保留，不手动标为误报。

## [#103](https://github.com/songfei1983/open-ads/security/code-scanning/103) 项目许可

初始提交 `db354a6` 包含 MIT 许可证，后于 `5e39cef` 删除。第三方组件和字体的许可只适用于相应资源。经项目所有者确认，本次从初始提交逐字恢复 [MIT 许可证](../../LICENSE)，保留原版权声明。
