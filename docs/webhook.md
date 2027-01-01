# 项目流水线 Webhook 调用说明

本文说明如何从 Gitee、GitLab 或自定义 CI 平台调用 Pipewright 的公开 Webhook 接口，触发项目流水线运行。

## 1. 接口地址

```http
POST http://<host>:<port>/api/webhooks/<webhookToken>
Content-Type: application/json
```

- 接口为公开端点，不需要登录 Cookie，也不校验 CSRF。
- `<webhookToken>` 可在项目 **触发设置 → Webhook 接入 → 接收端点** 获取；也可通过 `GET /api/projects/{id}/trigger` 获取 `webhookUrl`（格式为 `/api/webhooks/<token>`）。
- 签名密钥在 **触发设置 → Webhook 接入 → 重置签名密钥** 时生成；明文只在重置响应中返回一次，之后仅显示掩码。仓库端配置的 Secret Token 必须与该 `whsec_...` 密钥一致。

## 2. 请求头

### 2.1 事件头

必须提供以下任意一个事件头：

- `X-Gitlab-Event: <事件名>`
- `X-Gitee-Event: <事件名>`

支持的事件名（大小写敏感）：

| 事件名 | 对应触发开关 | 说明 |
|---|---|---|
| `Push Hook` | `push` | 分支推送 |
| `Tag Push Hook` | `tag` | 标签推送/创建（标签删除事件会被忽略） |
| `Merge Request Hook` | `pullRequest` | Pull Request / Merge Request |
| `Release Hook` | `release` | 发布 Release |

若对应开关未打开，请求返回 `accepted: false, ignored: "event_not_subscribed"`。

### 2.2 认证头

平台支持两种认证方式，任意一种通过即可：

1. **明文密钥模式（自定义 CI 推荐）**
   - 在 `X-Gitlab-Token` 或 `X-Gitee-Token` 中直接传入平台生成的 `whsec_...` 密钥。
   - 明文相等即通过；可不传时间戳。

2. **HMAC 签名模式**
   - `X-Gitee-Token`（或 `X-Gitlab-Token`）传入：

     ```text
     base64(HMAC-SHA256(key=secret, msg=timestamp + "\n" + secret))
     ```

   - 同时传 `X-Gitee-Timestamp`（秒或毫秒 Unix 时间戳，平台自动识别）。
   - 时间戳与服务器当前时间相差不能超过 5 分钟（防重放）。
   - 使用 HMAC 时必须提供时间戳；密码模式下若提供时间戳也会校验 5 分钟窗口。

### 2.3 幂等 / 投递 ID

为了重复投递不重复创建运行，建议每次投递带唯一 ID，平台按以下优先级读取：

1. `X-Gitee-Delivery`
2. `Idempotency-Key`
3. `X-Gitlab-Event-Uuid`
4. `X-Gitlab-Webhook-Uuid`

如果都不提供，平台会用事件类型 + 分支/标签名 + 提交 SHA 派生去重键。相同投递 ID 再次到达时返回：

```json
{"accepted":false,"ignored":"duplicate"}
```

## 3. 请求体

请求体为 JSON，按不同事件提供对应字段即可。平台解析所需字段如下（兼容 Gitee 和 GitLab 常见载荷）：

| 字段 | 说明 |
|---|---|
| `username` | **多租户路由字段**：指定该投递按哪个用户的库匹配触发配置。见下方"多租户路由" |
| `user_name` | 同 `username` 的别名（GitLab 原生载荷即含此字段，值为 GitLab 用户名；与平台用户名一致时可直接路由） |
| `ref` | 引用名：分支为 `refs/heads/<branch>`，标签为 `refs/tags/<tag>`；用于匹配触发配置的“分支/标签”映射 |
| `after` | 推送后的提交 SHA；删除分支/标签时为全 0 |
| `checkout_sha` | 实际检出的提交 SHA；tag 事件优先使用该字段 |
| `head_commit.id` | Gitee/GitHub 风格 push 的提交 SHA |
| `pull_request.head.ref` / `pull_request.head.sha` | Pull Request 事件的分支与提交 |
| `commits` | 本次改动的提交列表；每项可含 `added`、`modified`、`removed`，用于路径过滤 |
| `release.tag_name` / `release.target_commitish` | Gitee/GitHub 风格 Release 事件的标签名与目标提交 |
| `tag` / `commit.id` | GitLab Release 事件的标签名与提交 |
| `object_attributes.source_branch` / `object_attributes.last_commit.id` | GitLab Merge Request 事件的分支与提交 |

提交 SHA 按以下优先级解析（自动跳过空值及全零 SHA）：

```text
checkout_sha -> after -> head_commit.id -> pull_request.head.sha
-> object_attributes.last_commit.id -> commit.id -> release.target_commitish
```

Tag Push 事件建议同时提供 `ref` 和 `checkout_sha`（或 `after`）：

```json
{
  "ref": "refs/tags/p20261225-01",
  "checkout_sha": "21906dd53ab2e9fb03e7c92f292bec538c0d5fd6",
  "after": "21906dd53ab2e9fb03e7c92f292bec538c0d5fd6"
}
```

分支 Push 事件示例：

```json
{
  "ref": "refs/heads/main",
  "after": "c8e423a97fb5b86cfc0a25232bb37363041e7548",
  "commits": [
    {
      "id": "c8e423a97fb5b86cfc0a25232bb37363041e7548",
      "added": [],
      "modified": ["src/app.go"],
      "removed": []
    }
  ]
}
```

说明：

- 删除分支或标签时 `after` 为 40 个 `0`，平台会返回 `ignored: "deleted_ref"`，不会创建运行。
- 路径过滤只在 `commits` 中存在文件列表时生效；没有文件列表时按“无法获取改动文件”放行，不阻止触发。
- Tag / Release 事件的运行分支使用项目默认分支（如 `main`），标签名写入运行的 `trigger.tag`，用于 `${TAG}` 等变量。

### 3.1 多租户路由（username 字段）

多用户（多租户）部署下，触发配置保存在每个用户自己的数据库中。调用方在请求体 JSON
顶层携带 `username`（或 `user_name`）字段，平台据此直接路由到该用户的库并匹配其触发
配置，**无需遍历所有用户库**：

```json
{
  "username": "alice",
  "ref": "refs/heads/main",
  "after": "c8e423a97fb5b86cfc0a25232bb37363041e7548"
}
```

路由规则：

- `username` 合法且对应用户库存在 → 在该用户库内定位端点、验签、匹配并创建运行。
- 缺失 `username` 或非法（如含路径分隔符）→ 按主库匹配；legacy 单管理员部署无需该字段。
- 仅凭 `username` 选中库并不能创建运行：目标库内的 webhook 端点仍需验签通过（401 语义不变），
  且分支/标签映射仍需命中；`DEBUG=1` 日志会输出 `tenant="<username>"` 便于排查。
- GitLab 原生推送载荷自带 `user_name`（GitLab 用户名）；若与平台用户名一致即可直接路由，
  无需改造推送模板。

## 4. 触发匹配规则

收到合法投递后，平台按以下顺序处理：

1. 校验 token 是否存在、签名/时间戳是否合法。
2. 校验事件开关是否已勾选。
3. 取 `ref` 末段作为引用名（分支名或去掉 `refs/tags/` 前缀的标签名）。
4. 使用该项目触发设置中的 **分支/标签映射**（支持 `*` 通配）匹配引用名。
5. 若配置了路径过滤，则按 `commits` 改动文件 glob 匹配。
6. 命中后创建 `webhook` 类型运行，并把映射中的环境、目标服务器写入运行上下文。

未命中映射时，按项目设置的“未匹配策略”返回：

- `unmatched_ignored`：忽略，不产生运行记录。
- `unmatched_recorded`：记录投递，但不创建可执行运行。

因此调用前需要确保：项目已打开对应事件开关，并且映射规则能匹配本次分支/标签名（例如 tag `p20261225-01` 需要配置 `p*` 或 `p20261225-01`）。

## 5. 响应

命中并创建运行（HTTP 200）：

```json
{
  "accepted": true,
  "runId": "89d973a1-1e39-4719-afca-cd6ac4400ccc"
}
```

未命中或被忽略（HTTP 200）：

```json
{
  "accepted": false,
  "ignored": "event_not_subscribed"
}
```

常见 `ignored` 值：

| 值 | 含义 |
|---|---|
| `event_not_subscribed` | 事件未勾选 |
| `no_branch_match` | 未匹配任何分支/标签映射 |
| `unmatched_ignored` | 未匹配且未匹配策略为忽略 |
| `unmatched_recorded` | 未匹配且未匹配策略为记录但不部署 |
| `path_no_match` | 改动文件未命中路径过滤 |
| `duplicate` | 同一投递重复到达 |
| `deleted_ref` | 分支/标签删除事件 |

错误响应：

| HTTP 状态 | 含义 |
|---|---|
| `400` | 请求体过大或读取失败 |
| `401` | 签名/密钥校验失败，或时间戳缺失/超窗 |
| `404` | `<webhookToken>` 不存在 |
| `500` | 服务器内部错误 |

## 6. 调用示例

### 6.1 明文密钥模式（GitLab 风格请求头）

```bash
curl -X POST "http://127.0.0.1:8080/api/webhooks/<token>" \
  -H "Content-Type: application/json" \
  -H "X-Gitlab-Event: Tag Push Hook" \
  -H "X-Gitlab-Token: whsec_xxxxxxxx" \
  -H "Idempotency-Key: 6f4e3c2b-1a09-4b8c-9d7e-1234567890ab" \
  -d '{
    "ref": "refs/tags/p20261225-01",
    "checkout_sha": "21906dd53ab2e9fb03e7c92f292bec538c0d5fd6",
    "after": "21906dd53ab2e9fb03e7c92f292bec538c0d5fd6"
  }'
```

### 6.2 明文密钥模式（Gitee 风格请求头）

```bash
curl -X POST "http://127.0.0.1:8080/api/webhooks/<token>" \
  -H "Content-Type: application/json" \
  -H "X-Gitee-Event: Push Hook" \
  -H "X-Gitee-Token: whsec_xxxxxxxx" \
  -H "X-Gitee-Delivery: custom-delivery-001" \
  -d '{
    "ref": "refs/heads/main",
    "after": "c8e423a97fb5b86cfc0a25232bb37363041e7548"
  }'
```

### 6.3 HMAC 签名模式（Bash）

```bash
TOKEN="<token>"
SECRET="whsec_xxxxxxxx"
TIMESTAMP="$(date +%s)"
SIGNATURE="$(printf '%s\n%s' "$TIMESTAMP" "$SECRET" | openssl dgst -sha256 -hmac "$SECRET" -binary | base64)"

curl -X POST "http://127.0.0.1:8080/api/webhooks/$TOKEN" \
  -H "Content-Type: application/json" \
  -H "X-Gitee-Event: Push Hook" \
  -H "X-Gitee-Token: $SIGNATURE" \
  -H "X-Gitee-Timestamp: $TIMESTAMP" \
  -H "X-Gitee-Delivery: custom-delivery-002" \
  -d '{"ref":"refs/heads/main","after":"c8e423a97fb5b86cfc0a25232bb37363041e7548"}'
```

## 7. 运行来源标识与调试日志

- 平台根据请求头识别代码平台并记录到运行记录的 `trigger.actor`：带 `X-Gitlab-*` 请求头或 `User-Agent: GitLab/...` 记为 `gitlab`，其他记为 `gitee`。运行列表/详情展示为 `Webhook · gitlab` 或 `Webhook · gitee`。
- 每条通过验签的投递会写入 `webhook_deliveries` 表，记录事件、分支/标签、提交 SHA、`outcome` 与 `runId`，用于幂等去重和排查。
- 设置环境变量 `DEBUG=1` 时，平台会把 Webhook 的接收、验签、解析与处理结果写入进程工作目录下的 `console.log`（不会输出 token 或密钥）。
