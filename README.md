# aliyun-cli-toolkit

两个独立的 Go CLI，把"上传/读取阿里云 OSS 资源"和"阿里云身份证 OCR+核验"从任何宿主应用里解耦出来。

- **`aliyun-media-cli`** — 阿里云 OSS：upload / sign-upload / inspect-upload / resolve / stat / list / delete
- **`aliyun-idcard-cli`** — 阿里云 CloudAuth：身份证 OCR + 二要素核验

## 特点

- **无需常驻进程**。浏览器签发和确认可在本机复用有时限的 STS 会话。
- **单二进制**：Go 编译，零运行时依赖。拷过去就能跑。
- **JSON I/O**：stdout 永远是机器可读 JSON；退出码标识成败。适合脚本、CI、Agent 调用。
- **Unix 组合**：两个 CLI 互不依赖，通过管道/编排协作。

## 浏览器多图上传

在 `sign-upload` 和 `inspect-upload` 上同时传入 `--session-prefix tenant/profile/gallery/`，值必须是服务端生成的对象路径的直接父目录（含末尾斜杠）。私密材料两次都传 `--private`。未指定目录时沿用单对象授权。只在同一权限范围内使用目录会话，切勿让浏览器决定目录。签名表单仍然逐文件生成。

缓存位于 profile 根目录下的 `browser-sts/`。目录仅运行用户可访问，文件含临时凭证，不要提交、记录或备份。可在 CLI 停止使用时清除。有效期与刷新策略见[设计说明](docs/DESIGN.md#浏览器直传sign-upload-和-inspect-upload)。

## 快速开始

```bash
# 构建
task build
# 产出 bin/aliyun-media-cli 和 bin/aliyun-idcard-cli

# 注册凭证（不进 git，存 ~/.config 或 $ALIYUN_MEDIA_CLI_HOME）
aliyun-media-cli profile add mamamate \
  --bucket mamamate --region cn-huhehaote \
  --endpoint oss-cn-huhehaote.aliyuncs.com \
  --role-arn acs:ram::...:role/... \
  --access-key-id ... --access-key-secret ... \
  --public-domain oss.mamamate.cn

# 上传（公开）
aliyun-media-cli upload --profile mamamate \
  --key media/photo.jpg --file ./photo.jpg --content-type image/jpeg
→ {"key":"media/photo.jpg","url":"https://...","visibility":"public","size":12345,"etag":"..."}

# 上传（私密，不返回 url）
aliyun-media-cli upload --profile mamamate \
  --key private/doc.jpg --file ./doc.jpg --private
→ {"key":"private/doc.jpg","visibility":"private","size":12345,"etag":"..."}

# 签发一份浏览器直传 OSS 的表单（有效期为 10 分钟）
aliyun-media-cli sign-upload --profile mamamate \
  --key private/doc.jpg --content-type image/jpeg --size 12345 --private
# 输出 JSON 含 url、fields、expiresAt。将 fields 原样传给浏览器，file 作为最后一项。

# 确认上传对象是否存在，读取元数据和最多 32 字节的文件头
aliyun-media-cli inspect-upload --profile mamamate --key private/doc.jpg
# 输出 JSON 含 exists，存在时还含 size、contentType、header（Base64）。

# 读取私密对象 → 短时签名 URL
aliyun-media-cli resolve --profile mamamate --key private/doc.jpg --ttl 15m
→ {"url":"https://...signed...","visibility":"private","expiresAt":"..."}

# 按精确 prefix 分页列举；nextCursor 原样传给下一页，null 表示结束
aliyun-media-cli list --profile mamamate --prefix media/2026- --limit 100
→ {"objects":[{"key":"media/2026-08/photo.jpg","lastModified":"2026-08-18T10:00:00Z","size":12345,"etag":"..."}],"nextCursor":null}

# 幂等删除一个精确 key；对象原本不存在时也返回相同成功结果
aliyun-media-cli delete --profile mamamate --key media/2026-08/photo.jpg
→ {"key":"media/2026-08/photo.jpg","deleted":true}

# 身份证核验（先 resolve 成可读 URL，再 verify —— 调用方编排）
FRONT=$(aliyun-media-cli resolve --profile mamamate --key .../front.jpg --ttl 5m | jq -r .url)
aliyun-idcard-cli verify --profile verify --front-url "$FRONT"
→ {"ok":true,"passed":true,"name":"张三","idCard":"...","requestId":"..."}
```

## 测试

默认测试不需要真实凭证，也不会访问或删除真实 OSS 对象。list/delete 和浏览器上传的协议测试使用本地 HTTP server 驱动真实 STS/OSS SDK，校验请求、最小权限 policy、分页和异常响应；已有云端集成测试仅在显式提供 `profiles.local/` 凭证时运行。

```bash
task test-cover   # 跑测试并报告仓库覆盖率；变更区域门槛 ≥85%
```

## 状态

✅ `aliyun-media-cli` — 完成（upload/sign-upload/inspect-upload/resolve/stat/list/delete/profile）
✅ `aliyun-idcard-cli` — 完成（verify/profile）

## 设计文档

- [docs/DESIGN.md](docs/DESIGN.md) — 架构设计
- [docs/plans/](docs/plans/) — 实现计划
- [CHANGELOG.md](CHANGELOG.md) — 版本变更

## License

Apache-2.0,详见 [LICENSE](LICENSE)。

Dedicated private GET links up to seven days: [configuration and boundaries](docs/seven-day-read-signing.md). Existing profiles use STS and support at most one hour.
