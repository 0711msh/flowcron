# Flowcron API 请求说明（当前版本）

本文档以 `internal/api/router.go` 和各 Handler 的实际实现为准。前端请求默认使用 `application/json`，受保护接口必须携带：

```http
Authorization: Bearer <access_token>
```

统一响应格式：

```json
{ "code": 0, "message": "success", "data": {} }
```

失败响应也使用 `code`、`message`，前端应展示后端返回的 `message`。列表查询使用 `page`、`page_size`，默认分别为 `1`、`20`，最大页大小为 `100`。

## 工作流接口

### 创建工作流定义

```http
POST /api/v1/workflows
```

请求体：

```json
{ "name": "每日销售报表", "description": "查询订单并发送报表" }
```

`name` 必填，长度 1–128；`description` 最长 512。用户身份从 JWT 获取，不能由前端传 `user_id`。成功返回 HTTP `201` 和 `WorkflowDefinition`：

```json
{
  "id": 10,
  "user_id": 7,
  "name": "每日销售报表",
  "description": "查询订单并发送报表",
  "status": "ACTIVE",
  "created_at": "2026-11-06T08:00:00Z",
  "updated_at": "2026-11-06T08:00:00Z"
}
```

### 查询工作流列表

```http
GET /api/v1/workflows?page=1&page_size=20
```

返回：

```json
{ "items": [], "page": 1, "page_size": 20, "total": 0 }
```

列表只包含当前 JWT 用户的工作流。

### 查询工作流详情

```http
GET /api/v1/workflows/{workflow_id}
```

`workflow_id` 必须是正整数。服务端会同时校验工作流归属当前用户。

### 保存草稿图

```http
PUT /api/v1/workflows/{workflow_id}/versions/{version_id}/draft
```

当前后端 Handler 的 JSON 字段名是单数 `node`、`edge`，前端必须使用下面的结构：

```json
{
  "node": [
    {
      "node_key": "query_orders",
      "name": "查询订单",
      "task_definition_id": 12,
      "task_type_snapshot": "HTTP",
      "payload_snapshot": { "method": "GET", "url": "https://example.com/orders" },
      "timeout_seconds": 60,
      "max_retry": 0,
      "retry_interval_seconds": 10
    }
  ],
  "edge": [
    { "from_node_key": "query_orders", "to_node_key": "send_email" }
  ]
}
```

节点 `node_key` 应使用 1–128 位字母、数字、下划线或短横线，且同一版本不能重复。边的起点和终点必须是本次节点列表中的 `node_key`，不能自指或重复。

当前后端保存实现直接绑定 `WorkflowNode`，因此前端需要随节点提交 `task_type_snapshot`、`payload_snapshot`、`timeout_seconds`、`max_retry`、`retry_interval_seconds`。这些字段来自用户已拥有的任务定义，前端不应让用户手工修改快照字段。

成功返回：

```json
{ "code": 0, "message": "success", "data": "保存工作流版本成功" }
```

### 发布版本

```http
POST /api/v1/workflows/{workflow_id}/versions/{version_id}/publish
```

无请求体。仅当前用户的 `ACTIVE` 工作流下的 `DRAFT` 版本可以发布；服务端会重新读取节点和边并校验 DAG。成功返回 `data: "工作流版本发布成功"`。

### 运行版本

```http
POST /api/v1/workflows/{workflow_id}/versions/{version_id}/run
```

无请求体。成功返回 `data: "工作流版本运行成功"`，服务端创建工作流实例并生成入口任务实例。

## 当前未暴露的工作流接口

后端目前没有注册以下路由，前端不能调用：

- 创建工作流版本：`POST /api/v1/workflows/{workflow_id}/versions`
- 查询版本列表：`GET /api/v1/workflows/{workflow_id}/versions`
- 查询版本图：`GET /api/v1/workflows/{workflow_id}/versions/{version_id}`

因此前端编辑器要求用户输入已有的 `version_id`；页面不会伪造创建版本请求。

## 前端调用顺序

1. `POST /workflows` 创建定义。
2. 通过后端当前已有的版本创建流程得到 `version_id`。
3. 从 `GET /tasks` 选择任务，组装节点和边。
4. `PUT .../draft` 保存整张草稿图。
5. `POST .../publish` 发布。
6. `POST .../run` 运行已发布版本。

工作流内部 Worker 接口位于 `/internal/v1/workers/*`，浏览器前端不得调用。
