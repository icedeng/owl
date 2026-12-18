# 121.37.88.13 现网 Owl 兼容升级、部署与数据迁移方案

2026-12-18 · 已完成兼容升级、迁移与生产切换。以下保留实施前方案和命令示例，当前目录、版本与放行证据以[实际发布记录](prod3/20261218-发布记录.md)为准。配套阅读 [第三方接口兼容与 40 项对照表](../docs/Owl-v1.3.35-第三方接口兼容与升级方案.md)。本文给出该服务器的具体选择，优先于通用部署示例。

## 1. 决策摘要

**保留 `15123`、原 SIP 身份、Docker 桥接网络、原端口映射及 SQLite。首轮仍以单容器同时运行 Owl 和 ZLM。新版使用独立数据副本，切换时停止旧容器并保留，恢复时只允许一个实例占用原入口。** 业务应用不能与旧实例同时收取生产 SIP 或写同一数据库。原有流连接会中断，安排维护窗口并验证原客户端自行恢复。

1. 第一轮解决实际高频调用、设备兼容、媒体地址、数据库升级以及 40 项文档差异。新增能力不改变原客户端的鉴权、地址和 ID。已有客户端不需要改成开放平台签名。
2. 目标产物为 Linux amd64 一体镜像，使用现有 [Dockerfile_zlm 最终阶段](../Dockerfile_zlm) 和通过演练固定的 ZLM 构建。不能只发布普通后端镜像，否则同容器的 `127.0.0.1:80` 上没有 ZLM。若需尽量缩小媒体变化，可先以已归档的旧媒体运行环境构建对照候选，只有同样通过新 Hook、RTC、抓拍和媒体接口检查才可选用。
3. **本次不切 PostgreSQL、不拆容器、不迁往 B 网关。** 当前库仅约 152 KiB。跨库、改网络和 API 改造同时发生会增加诊断及回滚难度。若副本证明新版 SQLite 无法满足实际写入、迁移或并发要求，暂停本路径，转第 10 节专项方案。
4. 不直接运行 [通用 v1 编排](v1/docker-compose.yml) 的初始化或发布命令。它使用 PostgreSQL、分离的 ZLM、宿主机网络和不同的容器路径，且宿主机 `8080` 已由其他业务映射。原有 `owl-gateway.service` 及其他业务保持原状。

## 2. 现场基线

现场检查时间为服务器本地时间 2026-12-18 11:25 起（UTC+8）。数据会随设备上线、下线和访问变化，正式发布前重新冻结快照。

| 核查项 | 现场结果 |
|---|---|
| 主机 | `yjkj-prod3`，SSH `root@121.37.88.13:6022`，x86_64。`/www` 独立卷约 500 GiB，检查时可用约 253 GiB，Docker 数据目录 `/www/docker` |
| 目标 | 实际为 **`gowvp_001`**，用户提供的 `owvp_001` 少了开头的 `g`。Compose 项目 `gowvp`，服务 `gowvp`，目录 `/www/gowvp`，文件 `docker-compose.yml`，策略 `unless-stopped` |
| 构建 | 宿主机本地 `127.0.0.1:15123/health` 与原公网入口版本一致，`v1.3.35` / `f5fa97b-260702`。运行镜像 `gowvp:amd64`，本地镜像 ID `sha256:038fdf1454560c8b329a6e0f5b5486772f9754ada739352e8f9162a34307a118`。该值用于核对 Docker 镜像，不能当作 tar 文件校验值 |
| 进程和网络 | `./gowvp` 与 `MediaServer`，工作目录 `/opt/media/bin`。`gowvp_default`，`172.19.0.0/16`，网关 `172.19.0.1`，容器 `172.19.0.2`，检查时只有该容器一个成员 |
| 挂载 | `/www/gowvp/data` → `/opt/media/bin/configs`，`/www/gowvp/zlm-logs` → `/opt/media/bin/log`，均为可写绑定 |
| 应用 | `data/config.toml`、`data/zlm.ini`、`data/data.db`、`data/cover`。应用日志约 1.1 GiB，ZLM 日志约 17 MiB。`www/rtp`、`www/snap`、`fflogs` 在旧容器可写层，不能假设都在挂载卷里 |
| 开关 | AI 和录像均为禁用，默认录像模式 `none`。保留该状态，原实例未设置 `OWL_*` 环境变量，未找到独立 `admin-credentials.toml`。旧配置开启 PProf，检查运维依赖后建议新实例默认关闭 |
| SIP | `15060` TCP/UDP，27 台设备均 `stream_mode=1`，无单独非空设备密码。沿用原平台 ID、域和全局注册密码，禁止用示例配置替换。在线设备记录的注册有效期为 3600 至 86400 秒，不能把它当作实时心跳周期 |
| ZLM | 节点 `local`，Owl 连接 `127.0.0.1:80`，ZLM 回调 `127.0.0.1:15123`。SDP 公网地址 `121.37.88.13`，国标快照回调基址为本机公网 `15123`。运行配置启用 fMP4 HLS，普通 HLS 和 MP4 录制关闭 |
| 密钥 | 仅在主机内做等值及新版撤销名单比对。主配置、SQLite `local` 节点和 ZLM 媒体密钥一致。管理员、SIP、JWT、RTMP、媒体 5 项均已配置且未命中当前源码已撤销示例值。仍需验证登录、注册和回调，未输出密钥 |
| 独立 B 网关 | `owl-gateway.service` 正在运行，配置目录 `/data/owl-gateway/config`。SIP `25060`、WSS `8443`、任务 HTTPS `9443`，配置媒体段 `30000–30199`。禁止切换其证书、进程、路由或端口 |

### 2.1 端口和媒体决策

| 宿主机 → 容器 | 用途和切换要求 |
|---|---|
| `15123 → 15123/tcp` | 原管理端、状态、登录、API、图片及播放代理。保持公网协议和路径，不做全站强跳转 |
| `15060 → 15060/tcp+udp` | 国标信令，保持外部入口、桥接网络和容器地址，核对 UDP 会话 |
| `20000–20500 → 同端口/tcp+udp` | 保留 Docker 映射。实际 RTP 使用范围见下文 |
| `18080 → 80/tcp`、`18443 → 443/tcp` | ZLM HTTP、HTTPS。核查外部直连及内网调用，保持既有访问限制，不新增放行 |
| `1554 → 554/tcp`、`11935 → 1935/tcp` | RTSP、RTMP。直接播放和推流需从实际使用网络验证外部端口 |
| `18000 → 8000/udp`、`19000 → 9000/udp` | 旧 RTC 和 SRT 映射。RTC 的 ICE 候选地址另验，不将 UDP 映射等同公网连通 |
| `10000 → 10000/tcp` | 保持原固定 RTP 入口。没有证据要求增加 UDP 映射 |

以上为 Docker 映射，未验证云安全组、外层 NAT 或每个端口的公网可达性。禁止清空整机防火墙或连接跟踪。特别检查以下三个差异。

**RTP 和 WebRTC。** Owl 配置和库中为 `20000–20500`，现场 `zlm.ini` 与 ZLM 运行接口均为 `rtp_proxy.port_range=20000–20100`、`rtc.port=8000`。新版 [ZLM 驱动](../internal/core/sms/driver_zlm.go) 默认把配置段首端口给 RTC，剩余分给 RTP，还可能重启 ZLM。如果照搬配置，结果为 RTC `20000`、RTP `20001–20500`。建议在兼容版本增加仅 `local` 节点可选的独立 RTC 和实际 RTP 配置，保持旧 RTC `8000`、实际 RTP `20000–20100`，外部映射继续保留。启动、重连、节点编辑与重启均需遵守覆盖值，不能只改 `zlm.ini`。现场先查旧 RTC 是否真正可用。若 ICE 对外宣告 `8000` 而公网实际只有 `18000`，需在隔离环境验证候选端口映射或为 RTC 采用一致的内外端口，再决定改动，不能用信令成功替代出画。

**播放出口。** [地址生成逻辑](../internal/core/sms/driver_zlm.go) 使用媒体节点端口，数据库记录为 `554/1935`。当前宿主映射为 `1554/11935`，先核对是否另有外部转发。为需要直连的旧客户端设置独立的对外端口映射，不能为修改返回地址而覆盖容器内 API、RTSP 或 RTMP 的实际端口。检查旧客户端是否使用固定地址、持久缓存或丢弃参数。对返回链接按实际消费验证 FLV、HLS 分片、WebSocket、WebRTC 与直接 RTSP/RTMP。

**回调鉴权。** 旧 ZLM 运行中的回调 URL 未发现 `secret` 查询参数。新版 [节点初始化](../internal/core/sms/node_manager.go) 会从配置重写 `local` 节点、下发含节点标识和密钥的回调。[接收端](../internal/web/api/media_server_webhook_auth.go) 校验密钥和归属。候选副本启动前在受控环境按新版要求生成回调配置，或验证首次连接能自动安装正确回调并恢复心跳。严禁展示完整 Hook URL。确认启动、心跳、按需拉流、播放、流状态变化和无人观看回调均正常。当前库里 `status=0`，现场 ZLM 查询成功，故上线依据应包含实时节点状态和实际媒体结果。

## 3. 实际调用决定实施优先级

按服务器日志时间统计 `[2026-12-15 08:00, 2026-12-18 08:00)`，固定 72 小时，汇总应用日志中可识别的请求。包含后台、第三方及可能的自动化，未按客户归因。仅凭这些日志不能断言所有第三方的行为。

| 方法和路径 | 样本 | 上线前检查 |
|---|---|---|
| `GET /channels` | 12,477 次 200 | 最优先。常见 `device_id` 为 20 位国标设备号，常用 `size=50&type=GB28181` 及 `size=100` 不传类型，另有 `size=10`。验证顺序、分页和总数 |
| `POST /channels/{id}/play` | 2,845 次 200 | 沿用通道内部 ID。200 只表明取址成功。ZLM 日志中存在 FLV 播放器记录，优先用原播放器验首帧、持续播放和重连 |
| `POST /channels/{id}/ptz` | 2,228 次，全部 400，涉及 8 个通道 | **文档外高频调用**。单列现网故障排查，全部失败请求耗时至少 1 秒，不能据此直接判定原因或设备能力 |
| `GET /devices`、`GET /devices/channels` | 1,141、184 次 200，各 1 次 401 | 旧 ID、子通道、缓存与重新登录。另有 `HEAD /devices/channels` 一次 404，确认用途后再决定是否适配 |
| `GET /login/key`、`POST /login` | 152、153 次 200 | 保留 RSA 和原登录格式。统计差异不能证明公钥缓存策略，须验证服务重启和令牌刷新 |
| `POST /channels/{id}/snapshot` | 60 次 200、44 次 400 | 约 42% 请求已失败，按设备与在线状态分组核对。目标为保住原成功场景，旧失败另列原因和处置 |
| `GET /channels/{id}/snapshot`、国标图片回传 | 76 次 200、3 次 200 | 保留原通道图片读取。现场另查到查询参数中有 `Bearer ` 前缀的令牌及 `_t`，回调为设备、封面、会话三段路径 |
| 其他 | 设备子路径 GET 19 次 200，媒体节点 GET 3 次 200，区域 GET 1 次 200 | 维持原字段和鉴权。10 项历史独有接口未在该窗口观察到，仍按配套文档补齐 |

业务日志没有足够的 `/proxy/sms` 后续消费明细，事件图片在旧日志里也可能被过滤。应补查现有代理、调用端实现或隔离回放。没有记录不能作为关闭兼容的理由。

**云台专项。** 保留 `action/speed/timeout/preset/group/aux/value` 及旧成功响应 `{"msg":"ok"}`，仅在旧契约下转换。用脱敏失败类别区分参数、能力、设备状态、SIP 响应及停止确认。优先用模拟设备验证，未经现场明确安排不自动重放动作，不因网络超时重复转动或虚报成功。需要现场运动验证时应由操作人确认安全范围及停止能力。全量失败尚未证明是客户端问题。

## 4. 数据资产与迁移规则

现场 `data/data.db` 为 SQLite，日志模式 `delete`，`PRAGMA quick_check` 为 `ok`，`foreign_key_check` 未返回异常。现库 `versions.version=0.0.23`，当前目标源码 `4ac56dbf` 在 [启动时声明](../internal/app/app.go) `0.0.36`。若后续兼容实现增加新表，以发布包实际声明及迁移清单为准。

| 表或目录 | 只读核查结果 | 策略 |
|---|---|---|
| `devices` | 27 台，20 在线、7 离线。全部 `type=''`，内部 ID 以 `gb` 开头，国标号为 20 位数字，均有关联国标通道 | 保留全部，包括离线设备。按下节在副本补齐类型，保留原有认证字段、传输模式、设备及国标 ID |
| `channels` | 46 个，全部 `GB28181`，内部 ID 以 `ch` 开头。检查时 20 在线。无孤儿、父设备编码不符、计数不符或重复国标号组合。4 个通道的国标号与其设备号相等 | 核对 `(id,did,device_id,channel_id)` 整组，保留 `app/stream/config/ext`。不得把设备号相同的合法通道去重。旧 `is_playing` 有离线残留，依赖最新媒体状态重建 |
| `media_servers` | 1 个 `local` | 保留节点 ID、密钥及绑定，允许核准的节点运行态刷新 |
| `recordings` | 2 行，均 `path='.'`，大小、时长和对象数为 0，两行均有关联通道 | 保留索引并标为待核实。禁止把 `.` 当可删除文件或录像根目录，不计为两份可播放录像。核对原容器内实际文件及清理逻辑，演练中禁用相关清理直至确认安全 |
| `unique_ids` | 97 行 | 原样保留，验证下一次分配无冲突，不做重置。新版启动预分配引起的新增单独核查 |
| `versions`、`configs`、`events` | 分别 1、0、0 行。现场共 8 张业务表，无 `stream_pushs`、`stream_proxys` | 版本由迁移逻辑推进，不手改。保留空表。该站点无需执行历史推拉流重建或预建虚拟设备 |
| `data/cover` | 约 16 MiB、40 个非空 JPG，其中 36 个直接按通道内部 ID 匹配 | 40 个全量保留，逐文件核校验值。其余 4 个不视为垃圾，缺封面的通道也不凭空补图。旧图片沿用原读取路径，不伪造抓拍时间或历史记录 |

### 4.1 空类型修复与身份核验

[设备模型](../internal/core/ipc/device.model.go) 可通过旧标识识别国标设备，但 [设备列表](../internal/core/ipc/device.go) 按类型直接做数据库等值过滤。空类型会让新版按 `type=GB28181` 查询时漏掉存量设备。建议一次性规范化到 `GB28181`。如原客户端严格依赖空类型，先在旧响应模型保留其历史表示，再规范化数据库。目录刷新与再次注册不得写回空类型。

以下为迁移设计示例，**仅供离线目标副本使用**。预检必须确认目标与生产源的真实路径和文件 inode 均不同，目录没有反向软链接。目标库先以只读模式预查，按冻结清单确认候选行数及关联。正式执行工具须在事务中检查 `changes()`，匹配时提交，否则回滚。二次运行应变更 0 行。不能仅凭当前数字长期写死 27。

```sql
BEGIN IMMEDIATE;
UPDATE devices AS d SET type = 'GB28181'
WHERE d.type = '' AND substr(d.id,1,2) = 'gb'
  AND length(d.device_id) = 20 AND d.device_id NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM channels c WHERE c.did = d.id)
  AND NOT EXISTS (
    SELECT 1 FROM channels c WHERE c.did = d.id
      AND (c.type IS NOT 'GB28181' OR c.device_id IS NOT d.device_id)
  );
SELECT changes() AS normalized;
-- 由调用方按冻结清单和键集合核对，再选择 COMMIT 或 ROLLBACK。
```

### 4.2 升级与逐项核对

1. 复制原 SQLite 文件及配置到候选目录。仅对停写且一致的源可直接复制。在线预演使用 SQLite Backup API 或 `.backup` 获取一致快照，记录封面同步时间；正式切换必须重新制作最终快照。保留独立、禁止应用写入的原始恢复点。
2. 对候选副本执行上节修复。将旧 TOML 通过新版解析和 SIP 校验，在隔离实例触发应用自带迁移。首次启动可能修改 TOML、ZLM 文件及凭据，绝不把 `/www/gowvp/data` 直接挂到候选。查看每项 DDL 及初始化错误，确认数据库版本、目标表、列、索引和默认值，包括设备历史、抓拍、事件、录像归属和媒体节点。对比同一构建生成的新空库结构。版本记录更新不等于所有结构可用。
3. 关停隔离候选并静态比对。示例在 `sqlite3 -readonly` 打开的候选库中执行，`old` 指向同批只读备份。下列差集计数均应为 0，完整性返回 `ok`。封面逐文件核对，配置敏感值只输出匹配结果。

```sql
PRAGMA query_only = ON;
ATTACH DATABASE 'file:/REPLACE_WITH_FROZEN_BACKUP/data.db?mode=ro' AS old;
PRAGMA main.integrity_check;
PRAGMA main.foreign_key_check;
SELECT version FROM main.versions;
SELECT count(*) AS devices_missing FROM (
  SELECT id,device_id,stream_mode FROM old.devices EXCEPT
  SELECT id,device_id,stream_mode FROM main.devices);
SELECT count(*) AS devices_added FROM (
  SELECT id,device_id FROM main.devices EXCEPT SELECT id,device_id FROM old.devices);
SELECT count(*) AS channels_missing FROM (
  SELECT id,did,device_id,channel_id,type,app,stream FROM old.channels EXCEPT
  SELECT id,did,device_id,channel_id,type,app,stream FROM main.channels);
SELECT count(*) AS channels_added FROM (
  SELECT id FROM main.channels EXCEPT SELECT id FROM old.channels);
SELECT count(*) AS orphan_or_mismatch FROM main.channels c
  LEFT JOIN main.devices d ON d.id = c.did
  WHERE d.id IS NULL OR c.device_id IS NOT d.device_id;
SELECT count(*) AS recordings_missing FROM (
  SELECT id,cid,path FROM old.recordings EXCEPT SELECT id,cid,path FROM main.recordings);
SELECT count(*) AS ids_missing FROM (
  SELECT id FROM old.unique_ids EXCEPT SELECT id FROM main.unique_ids);
SELECT count(*) AS untyped FROM main.devices WHERE type IS NULL OR type = '';
```

4. 对比 `config/ext` 的规范化 JSON、设备密码和各节点归属，核对事件与录像的主键、数量和文件。任何新增默认数据须在迁移清单中有解释。重启候选一次，确认迁移幂等、原账号仍可登录、旧 ID 仍能调取原通道。不要把演练生成的测试数据带入生产。
5. 若 `0.0.23` 直升失败，保留失败副本及脱敏错误，回到原快照。为确切缺失项补分步 DDL、回填或经验证的中间版本，再做完整演练。严禁先抬高版本号、跳过失败表或直接删除资料。

## 5. 发布包与目标布局

目标代码基于远端默认分支 `codex/v2.2.0` 当前提交 `4ac56dbf` 加上经过核验的兼容变更。当前分支名、`VERSION`、历史发布名不能互相替代。锁定实际发布提交、Go 构建号、前端产物、ZLM 提交、镜像 ID 与压缩包 SHA-256。未提交的其他开发内容不能混入发布包。

```text
/www/gowvp/                             现网保留
  docker-compose.yml                    原 Compose 项目 gowvp
  data/                                 原目录停服后保持不变
  zlm-logs/                             原媒体日志
/www/gowvp-upgrade/                     拟新增，root 专用
  releases/<release>/                   镜像包、校验清单、现场专用 Compose
  backups/<cutover>/                    旧镜像、配置、SQLite、封面与挂载清单
  rehearsal/<run>/                      隔离演练副本，禁止接生产流量
  instances/<cutover>/data/             由最终快照生成的新版可写数据
  instances/<cutover>/zlm-logs/         新版独立媒体日志
  reports/<cutover>/                    脱敏核对报告及回滚记录
```

**构建参考**，仅在干净的固定发布源码上执行。构建上下文不得包含生产配置、凭据、SSH 私钥或运行数据。当前示例未构建。`RELEASE` 由发布流程指定不可复用的唯一版本，显式校验 `make` 传入的版本元数据和目标产物，构建时避免将本地 `/api` 代理前缀打进前端。

```bash
set -euo pipefail
: "${RELEASE:?需要固定发布版本}"
test -z "$(git status --porcelain)"
VITE_API_BASE_URL=/ make build/local GOOS=linux GOARCH=amd64 VERSION="$RELEASE"
test -x build/linux_amd64/bin
VITE_API_BASE_URL=/ docker build --platform linux/amd64 -f Dockerfile_zlm \
  --build-arg ZLM_COMMIT=2fa539807370c4bcfca9801bde1dd2fdd95ba113 \
  -t "owl-compat:$RELEASE" .
docker image save "owl-compat:$RELEASE" -o "owl-compat-$RELEASE.tar"
sha256sum "owl-compat-$RELEASE.tar" > "owl-compat-$RELEASE.tar.sha256"
```

该 Dockerfile 最终阶段会再次构建管理端，实际使用 [生产环境配置](../admin-ui/.env.production)，宿主环境变量本身不会自动传入 Docker 构建阶段。使用具备 `sha256sum` 的 Linux 构建机，或以等价的 `shasum -a 256` 生成校验文件。镜像须包含 `/opt/media/bin/gowvp`、`MediaServer`、`default.pem`、FFmpeg、FFprobe 及新版 `www/index.html`。不要使用 `--target zlm-runtime` 作为最终镜像。远端加载前用可信发布清单核验，加载后核对架构、镜像 ID、启动命令和 `/health`。保留 `gowvp:amd64` 原标签。

### 5.1 现场专用 Compose 草案

以下为待演练的配置，不是已部署文件。采用独立项目 `owl-prod3`，候选容器 `gowvp_001_next`，原容器保留名称以便快速恢复。现场若存在依赖容器名或服务名的监控和备份，应在切换时同步修改其目标。宿主的公网 HTTP、SIP 和媒体地址维持不变。

```yaml
services:
  owl:
    image: owl-compat:${RELEASE:?release required}
    platform: linux/amd64
    pull_policy: never
    container_name: gowvp_001_next
    restart: unless-stopped
    stop_grace_period: 60s
    working_dir: /opt/media/bin
    command: ["./gowvp"]
    environment:
      TZ: Asia/Shanghai
    ports:
      - "15123:15123/tcp"
      - "15060:15060/tcp"
      - "15060:15060/udp"
      - "20000-20500:20000-20500/tcp"
      - "20000-20500:20000-20500/udp"
      - "10000:10000/tcp"
      - "18080:80/tcp"
      - "18443:443/tcp"
      - "1554:554/tcp"
      - "11935:1935/tcp"
      - "18000:8000/udp"
      - "19000:9000/udp"
    volumes:
      - type: bind
        source: ${INSTANCE:?instance required}/data
        target: /opt/media/bin/configs
        bind: {create_host_path: false}
      - type: bind
        source: ${INSTANCE:?instance required}/zlm-logs
        target: /opt/media/bin/log
        bind: {create_host_path: false}
    networks: [original]
    logging:
      driver: json-file
      options: {max-size: "20m", max-file: "5"}
networks:
  original:
    external: true
    name: gowvp_default
```

`INSTANCE` 为本次新实例的绝对路径，必须位于 `instances/<cutover>` 下。`RELEASE` 和 `INSTANCE` 由版本目录中的受控参数文件提供。禁止挂原数据、空目录、带生产凭据的源码目录或替换容器 `www` 为旧静态页面。应用自身日志另行设置轮转及敏感参数脱敏。通过宿主机本地 `/health` 和媒体接口做就绪检查。

当前 `gowvp_default` 只有一个成员，原 Compose 使用动态分配。独立项目复用原网络不保证一定分到 `.2`。先模拟相同 IPAM 的停旧启新及回滚。若现有网络支持显式地址且验证停旧后释放，可在候选网络项固定 `172.19.0.2`。否则启动即核对实际分配结果，有差异时暂停放行并验证 UDP 会话或恢复原实例。严禁在此过程中执行原项目 `down`、移除原网络、清空 conntrack 或重启 Docker。维护期间防止旧 Compose 被自动拉起。

## 6. 隔离演练与备份

以下命令是发布操作示例，只在具备已核准发布包、独立演练目录和维护授权后按阶段使用，未在生产执行。每阶段失败停止，禁止整篇串联运行。使用受控 SSH 登录，密钥保留在运维终端，禁止上传到容器或仓库。

### 6.1 准备恢复点

- 在 `/www/gowvp-upgrade` 下创建本次专用目录，`umask 077`，目录权限 `0700`，敏感文件 `0600`。用只读清单保存端口、镜像 ID、挂载、Compose 归属、网络、运行开关和数据摘要。旧 tar 文件须校验实际镜像，建议直接从运行镜像 ID 另存恢复包。
- 将恢复包加密后另存到已批准的独立受控存储，确认能加载、恢复及登录。同一 `/www` 卷上的副本只能用于快速回切，不能应对卷损坏。记录库与文件备份时刻、摘要、恢复耗时以及可用磁盘。
- 旧日志仅限受控归档，不复制给候选应用。特别注意旧版可能记录令牌查询串。旧容器未挂载的 `www/snap`、`www/rtp` 单独盘点，冻结窗口确认有无仍被直接引用的静态文件。确需保留的资源单独备份，禁止把整棵旧 `www` 或旧的实时分片覆盖到新管理端。

```bash
set -euo pipefail
umask 077
ROOT=/www/gowvp-upgrade
RUN=$(date +%Y%m%d-%H%M%S)
B="$ROOT/backups/$RUN"
R="$ROOT/rehearsal/$RUN"
test ! -e "$B" && test ! -e "$R" || exit 1
install -d -m 700 "$B" "$R/data" "$R/zlm-logs"
OLD_IMAGE=$(docker inspect --format '{{.Image}}' gowvp_001)
test "$OLD_IMAGE" = 'sha256:038fdf1454560c8b329a6e0f5b5486772f9754ada739352e8f9162a34307a118'
docker image save "$OLD_IMAGE" -o "$B/old-image.tar"
cp -a /www/gowvp/docker-compose.yml "$B/"
(cd "$B" && sha256sum old-image.tar docker-compose.yml > SHA256SUMS)
sqlite3 -readonly /www/gowvp/data/data.db ".backup '$R/data/data.db'"
rsync -a --exclude='/data.db*' --exclude='/logs/' /www/gowvp/data/ "$R/data/"
test "$(sqlite3 -readonly "$R/data/data.db" 'PRAGMA integrity_check;')" = ok
```

预演副本中的敏感凭据只能在同等保护的环境使用，普通功能联调优先换成测试凭据。切换前必须完成从原恢复包还原的独立实测，确认旧程序可处理相同 ID、数据库和旧配置。

### 6.2 两类演练

1. **迁移演练**使用 `--network none`、无宿主端口、无 Docker Socket、无生产挂载的一体容器，内部进程只使用自己的回环地址。只挂 `$R/data` 和 `$R/zlm-logs`。确认 `data.db`、`config.toml` 和 `zlm.ini` 均存在，配置只引用本容器，关闭生产外联、自动清理及非必要任务。核实版本迁移、凭据转换、ZLM 启动与二次启动，退出后执行第 4 节比对。若需要网络才能启动，使用无出站路由的隔离网段和测试依赖，不能直接改接生产网络。
2. **业务演练**另用脱敏副本、模拟 SIP 设备和隔离媒体网络，原接入程序通过专用测试网络访问等价入口。选择至少一台单通道和一台多通道样例、一个离线样例、一个带原封面的样例。验证原登录、分页、播放、抓拍、回调和错误处理。模拟令牌过期、改密、服务重启和地址重连。禁用对实际生产设备的重复注册、云台控制、配置下发和删除。
3. **回滚演练**在等价桥接网络验证停旧、迁移、启动、原 IP 分配及切回，记录实际耗时。存在超过千条端口映射，容器创建与回切耗时要实测。发布记录填写维护窗口结束时刻、实测最坏恢复时长、安全余量、业务负责人和可接受的增量处理方式。最晚回切时刻取窗口结束时刻减去最坏恢复时长和安全余量。

## 7. 正式切换操作单

### 7.1 切换前

- 核对主机、`gowvp_001`、Compose 文件、镜像 ID、挂载、数据库版本和端口与冻结表一致。设备增减时刷新清单并解释，不使用过时数字强行恢复。保存当时在线设备及关联的内部 ID 集合、最近心跳、关键通道、媒体流数和独立网关状态。
- 核实兼容改造已完成，当前分支原样构建不能直接上线。发布目录校验 tar 并加载候选镜像，校验新旧镜像均可离线启动。用 `docker compose ... config --quiet` 校验专用编排，核实绑定目录及网络。检查中断窗口和回滚时限。
- 现网为 Docker 直接映射。提前验证站点专用维护限制，先只允许验收来源使用管理入口，保留国标回调实际所需路径和 SIP、媒体流量。若入口无法区分管理请求和设备回调，采用候选应用内按方法和路径限制业务写入。不得假定已有可切换的反向代理。若无法限制写入，须在切换之前确认增量对账和回滚可行。

### 7.2 冻结、停旧、制作最终副本

停止外部变更并排空在途抓拍，确认旧服务无正在执行的必要写操作，记录切换前最后令牌签发上界及时间偏差。停止 `gowvp_001` 会同时中断 Owl 和媒体服务。以下 `CUT`、`B0` 和 `INSTANCE` 须记录到发布单，跨终端使用同一批次。

```bash
set -euo pipefail
umask 077
ROOT=/www/gowvp-upgrade
CUT=$(date +%Y%m%d-%H%M%S)
B0="$ROOT/backups/$CUT-final"
INSTANCE="$ROOT/instances/$CUT"
test ! -e "$B0" && test ! -e "$INSTANCE" || exit 1
install -d -m 700 "$B0/data" "$INSTANCE/data" "$INSTANCE/zlm-logs"
test "$(docker inspect -f '{{.State.Running}}' gowvp_001)" = true
docker stop --time 60 gowvp_001
test "$(docker inspect -f '{{.State.Running}}' gowvp_001)" = false
date -Is > "$B0/old-stopped-at"
cp -a /www/gowvp/docker-compose.yml "$B0/"
rsync -a --exclude='/logs/' /www/gowvp/data/ "$B0/data/"
test "$(sqlite3 -readonly "$B0/data/data.db" 'PRAGMA integrity_check;')" = ok
(cd "$B0" && find data -type f -print0 | sort -z | xargs -0 sha256sum > data.sha256)
rsync -a "$B0/data/" "$INSTANCE/data/"
(cd "$INSTANCE" && sha256sum --quiet -c "$B0/data.sha256")
```

如非正常退出或存在待恢复日志，先保留全套文件，对第二份副本做 SQLite 恢复及完整性检查，不能删除 journal、WAL 或 SHM 后强行上线。旧镜像、独立存储备份、原数据目录和最终冻结清单组成同一恢复点。

### 7.3 离线升级、接管和放行

1. 仅对 `$INSTANCE/data` 完成第 4 节处理，采用与预演相同的离线迁移启动方式。核对无新增不可解释差异，停止隔离迁移进程，保留迁移后的静态报告。校验管理员账号、SIP 密钥、媒体密钥、回调配置、录制关闭状态与原入口。不得重新运行首次初始化。若进入过渡期，固定 `T0` 为旧服务停止时间，最长 72 小时且不超原令牌有效期，不允许重启延长。
2. 在版本目录生成 `site.env`，仅保存已验证的 `RELEASE` 和最终 `INSTANCE` 绝对路径。对照实际解析的挂载源，确保与冻结原件不同。使用独立项目启动。以下命令假设当前目录为该发布目录，应用内维护限制或等价控制已就绪。

```bash
set -euo pipefail
test "$(docker inspect -f '{{.State.Running}}' gowvp_001)" = false
docker compose --env-file site.env -p owl-prod3 -f compose.yml config --quiet
docker compose --env-file site.env -p owl-prod3 -f compose.yml up -d --no-build --pull never owl
docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' gowvp_001_next
curl -fsS --max-time 5 http://127.0.0.1:15123/health
systemctl is-active owl-gateway.service
```

3. 在演练确认的启动时限内等待初始化。检查就绪状态、网络地址、端口、实际挂载、版本及构建号，确认媒体节点 `local` 在线且没有反复重启。读取实际 ZLM 配置确认媒体范围及回调，不输出敏感值。检查 B 网关在用业务。任一失败交由第 9 节处理。
4. 先用原接入方式完成第 8 节关键验收，再解除维护限制。放行时记录第一笔外部写入，持续跟踪新数据和告警。不要在候选暴露生产网络后把数据库视为静态快照，SIP 心跳和媒体回调已经可以产生写入。

## 8. 验收与观察

| 阶段 | 必须满足的结果 |
|---|---|
| 接管前 | 备份恢复已演练。原主键和关联差集为 0，完整性正常，历史文件校验一致，原账号有效，旧配置无非预期轮换，原实例可回切 |
| 接管后 | 预期构建号、`local` 节点、Hook 鉴权、RTC/RTP 及 B 网关正常。按真实到达的新心跳核实切换前在线设备的恢复，至少观察两个已测心跳周期。离线 7 台按切换时基线评估，不能要求全部 27 台上线，也不能用数据库残留在线标记替代心跳 |
| 原调用方 | 用相同程序和历史 ID，完成登录、设备树、按国标号列通道、取址、FLV 实际出画、重连、原抓拍链接和图片展示。对活跃协议验证取流，不能只查 `/health`。旧成功样例无新增失败 |
| 旧问题 | 逐个对照原失败抓拍及 PTZ 的原因。没有可用旧成功样本的功能单列待确认。若集成方要求云台实际可用，应在发布前完成专项验证 |
| 放行后 | 按通道、集成方及路径跟踪 400、401、403、429、5xx、实际播放首帧、断流、抓拍、数据库锁、磁盘增长、ZLM 重启和网关状态。首次观察覆盖实际心跳与最长注册周期，后续跨 42 小时播放票据和 72 小时登录续期，再补低频业务 |

端口连通、`/health` 成功、数据库版本正确是必要条件。切换前仍需确认原客户端对公钥缓存、固定 URL、匿名图片、敏感字段的真实依赖。若不能由平台侧安全兼容，标记阻塞，不以恢复全局匿名访问代替验收。

## 9. 回滚与增量处理

**触发条件**包括数据错绑或丢失、权限异常、批量注册失败、关键客户端无法重登、原可用通道无法出画、地址/回调广泛失败、影响 B 网关或达到最晚回切时刻。先恢复维护限制，记录原因和时间。不要清理旧容器或将旧程序指向已升级的库。

1. 停止 `gowvp_001_next` 及仍在运行的隔离迁移进程，保留整个新实例目录、容器可写层、新库及日志。若失败发生在创建候选之前，直接核对原容器和挂载。确认生产端口已经释放。
2. 比较 `$B0` 与新版停写快照。只有心跳、在线标记、播放状态等可重建变化时，允许由旧服务重新接收。新增或修改的设备、通道、口令、事件图片、录像、区域与抓拍结果分别列清单。任何删除、改密和凭据撤销不得被旧快照自动复活。新增图片和录像按 ID 及文件归属另存，不能把新库直接复制回旧目录。
3. 有不可忽略的业务增量时，先执行预演过的旧结构回填与核对。无法无损表示时保留两边快照和对账结果，由发布负责人根据事前批准的数据保留边界决定受控恢复或向前修复。**没有增量同步机制，不承诺放行写入后的无损秒级回滚。**
4. 核实旧容器镜像、原目录和网络，确认没有会被恢复的已撤销权限后启动原容器。以下仅适用于已完成上述判断的情形。旧容器缺失时再从已校验镜像归档恢复原标签，用原 Compose 和原始目录重建，严禁让两个实例并行接入。

```bash
set -euo pipefail
# 候选容器存在时先执行停机，随后完成增量核对。
docker stop --time 60 gowvp_001_next
test "$(docker inspect -f '{{.State.Running}}' gowvp_001_next)" = false
```

```bash
set -euo pipefail
# 仅在旧数据、凭据、端口和增量核对通过后执行。
docker start gowvp_001
docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' gowvp_001
curl -fsS --max-time 5 http://127.0.0.1:15123/health
systemctl is-active owl-gateway.service
```

5. 确认 `v1.3.35 / f5fa97b-260702`、原账号和旧调用方自动重登、设备新心跳、播放、图片、媒体回调与网关正常。恢复原写入入口。记录未回填增量和用户可见影响。原容器、原库及归档保留至观察期完成且恢复责任人确认后另行清理。

## 10. 后续独立迁移到 PostgreSQL 的条件

若有实际并发瓶颈或统一运维需要，选择接口升级稳定后另设窗口。保持端口和 API 不变。先核对 [迁移工具白名单](../tools/db-migrate/main.go) 与**当时** SQLite 全部表、列及新增别名表。不能假定它已覆盖当前版本所有抓拍或网关表。发现差异先补工具或制定可验证的专项导入，不允许删表规避检查。

1. 在隔离环境创建独立空 PostgreSQL 库、最小权限应用角色及持久卷，不对公网开放数据库。保留原 SQLite 快照和媒体目录。通过受控环境注入连接，不写入方案、镜像或命令历史。
2. 按 [PostgreSQL 迁移说明](postgresql.md) 用只读 SQLite 备份导入，在接入写流量之前执行 `-check`，校验表、主键、序列、JSON、布尔、时区、设备通道关系、抓拍与录像文件引用。额外核查查询索引、空值和角色权限。
3. 完成同样的恢复演练后，正式停写、制作最终快照、重新导入空目标、校验、仅切换 Owl 的数据库连接并验证。不可让两个实例分别向新旧库写入。回切时按第 9 节保全增量，再恢复匹配的配置、库与媒体目录。

## 11. 发布负责人确认表

| 项目 | 当前状态 | 放行证据 |
|---|---|---|
| 目标主机、容器、端口及库 | 已只读核对 | 发布前刷新版本、设备关联、媒体配置及同机服务基线 |
| 原接入方兼容 | 已分析，未实施 | 40 项对照结果、文档外 PTZ 和实际原客户端验证记录 |
| 发布包与固定媒体端口 | 待实现及验证 | 制品摘要、网络演练、实际 ZLM 端口、回调和播放器结果 |
| 数据及回切 | 未执行 | 冻结清单、静态逐键对照、恢复实测耗时和增量处理记录 |
| 正式发布 | 未执行 | 变更负责人、维护起止、停止放行时刻、最晚回切时刻及业务确认 |
