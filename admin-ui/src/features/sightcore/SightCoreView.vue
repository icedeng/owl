<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import CryptoJS from 'crypto-js'
import RegionEditor from './RegionEditor.vue'
import ModalDialog from '../../components/ModalDialog.vue'
import { http } from '../../services/http'
import SchemaField from './SchemaField.vue'
import { initial, type Json, type Schema } from './schema'

type Row = Record<string, Json>
interface Capabilities { source_config_schema: Schema; model_manifest_schema: Schema; runtime_parameters_schema: Schema; management_schemas: Record<string, Schema>; grantable_scopes: string[] }
interface Connection { revision: number; enabled: boolean; base_url: string; lease_seconds: number; request_timeout_seconds: number; upload_timeout_seconds: number; service_token_configured: boolean; admin_token_configured: boolean; callback_secret_configured?: boolean }
interface Binding { channel_id: string; source_id: string; revision: number; fence: boolean; mode: string; last_error: string; deleted_at: string | null }
interface Setting { key: string; revision: number; value: Json; schema: Schema; application: Json }
interface Worker { id: string; epoch: number; settings_revision: number; desired_enabled: boolean; settings: Row; stale: boolean; heartbeat_at: string | null; status: string; observation: Row }
const route = useRoute(), router = useRouter()
const tabs = [{ id: 'sources', label: '通道与分析任务' }, { id: 'models', label: '模型中心' }, { id: 'workers', label: 'Worker 管理' }, { id: 'settings', label: 'AI 系统设置' }, { id: 'subscriptions', label: '事件订阅' }, { id: 'events', label: 'AI 图片事件' }, { id: 'releases', label: '发布与迁移' }, { id: 'credentials', label: '服务凭据' }, { id: 'connection', label: '平台连接' }]
const tab = computed(() => tabs.some(t => t.id === route.query.tab) ? String(route.query.tab) : 'sources')
const connection = ref<Connection>({ revision: 1, enabled: false, base_url: 'http://127.0.0.1:8010', lease_seconds: 120, request_timeout_seconds: 15, upload_timeout_seconds: 600, service_token_configured: false, admin_token_configured: false })
const connectForm = reactive({ enabled: false, base_url: 'http://127.0.0.1:8010', lease_seconds: 120, request_timeout_seconds: 15, upload_timeout_seconds: 600, service_token: '', admin_token: '', clear_admin_token: false, callback_secret: '' })
const caps = shallowRef<Capabilities>()
const bindings = shallowRef<Binding[]>([]), sources = shallowRef<Row[]>([]), models = shallowRef<Row[]>([]), workers = shallowRef<Worker[]>([]), settings = shallowRef<Setting[]>([]), subscriptions = shallowRef<Row[]>([]), events = shallowRef<Row[]>([]), releases = shallowRef<Row[]>([])
const workerSchema = shallowRef<Schema>({}), busy = ref(false), loading = ref(false), error = ref(''), message = ref(''), bindChannel = ref('')
const detail = shallowRef<Json | undefined>(), detailTitle = ref(''), imageURL = ref('')
const dialog = ref(''), title = ref(''), form = shallowRef<Json>({}), formSchema = shallowRef<Schema>({}), selected = shallowRef<Row>({}), configState = shallowRef<Row>({}), draftBase = ref(0), workerEnabled = ref(false)
const weights = ref<File>(), actionName = ref(''), actionImpact = shallowRef<Json>(), confirmAction = ref(false)
const operation = shallowRef<Row>(), releaseAction = ref('publish')
const legacyIsolated = ref(false), legacyIsolationNote = ref('')
const policy = reactive({ notify_open: true, notify_active: false, notify_closed: true, copy_images: true })
const background = ref(''), syncState = shallowRef<Row>({}), evidenceState = shallowRef<Row[]>([])
const credentials = shallowRef<Row[]>([])
const secret = ref(''), oneTimeNotice = ref('')
const previewState = shallowRef<Row>(), previewFrames = shallowRef<Row[]>([]), previewSource = ref(''), previewError = ref('')
let previewTimer: ReturnType<typeof setTimeout> | undefined, previewExpiryTimer: ReturnType<typeof setTimeout> | undefined
const previewImage = computed(() => { const frame = previewFrames.value.find(f => typeof f.preview_jpeg === 'string'); return frame ? `data:image/jpeg;base64,${frame.preview_jpeg}` : '' })
const eventFilter = reactive({ source_id: '', model_version_id: '', target_code: '', region_id: '', rule_id: '', task_id: '', status: '', started_after: '', started_before: '' })
function eventQuery() { const query = new URLSearchParams({ limit: '100' }); for (const [key, value] of Object.entries(eventFilter)) if (value) query.set(key, key.startsWith('started_') ? new Date(value).toISOString() : value); return `events?${query}` }

let releaseKey = ''
const choices = computed(() => ({
  model_version_id: models.value.filter(m => m.state === 'ready' && m.enabled).map(m => ({ value: String(m.id), label: `${m.name} · ${m.version} (${m.id})` })),
  scopes: (caps.value?.grantable_scopes || []).map(value => ({ value, label: value })),
  region_ids: [{ value: 'full_frame', label: '全图' }, ...((form.value as Row)?.regions as Row[] || []).filter(r => !r.excluded).map(r => ({ value: String(r.region_id), label: String(r.name) }))],
  target_codes: models.value.flatMap(m => ((m.manifest as Row)?.targets as Row[] || []).map(t => ({ value: String(t.code), label: `${t.name} (${t.code})` }))).filter((v, i, all) => all.findIndex(x => x.value === v.value) === i),
  source_ids: bindings.value.filter(b => !b.deleted_at).map(b => ({ value: b.source_id, label: `${b.channel_id} (${b.source_id})` })),
}))
function failed(e: unknown) { const err = e as { response?: { data?: { error?: { message?: string; details?: Json }; msg?: string } }; message?: string }; const body = err.response?.data; error.value = body?.error?.message || body?.msg || err.message || '操作失败'; if (body?.error?.details) error.value += `：${JSON.stringify(body.error.details)}` }
async function run(task: () => Promise<void>) { if (busy.value) return; busy.value = true; error.value = ''; message.value = ''; try { await task() } catch (e) { failed(e) } finally { busy.value = false } }
async function remote<T>(method: string, path: string, data?: unknown, key?: string): Promise<T> { return (await http.request<T>({ method, url: `/admin/sightcore/remote/v1/${path}`, data, timeout: (path.endsWith('/artifact') || path.endsWith('/validation-sample') ? connection.value.upload_timeout_seconds : connection.value.request_timeout_seconds + 5) * 1000, headers: key ? { 'Idempotency-Key': key } : undefined })).data }
async function loadConnection() { connection.value = (await http.get<Connection>('/admin/sightcore/connection')).data; Object.assign(connectForm, connection.value, { service_token: '', admin_token: '', clear_admin_token: false, callback_secret: '' }) }
async function refresh() {
  loading.value = true
  try {
    await loadConnection()
    if (!connection.value.enabled) return
    caps.value = await remote<Capabilities>('GET', 'capabilities')
    const [b, m] = await Promise.all([http.get<{ items: Binding[] }>('/admin/sightcore/bindings'), remote<{ items: Row[] }>('GET', 'models?limit=200')])
    bindings.value = b.data.items; models.value = m.items
    await loadTab()
  } catch (e) { failed(e) } finally { loading.value = false }
}
async function loadTab() {
  if (!connection.value.enabled || tab.value === 'connection') return
  if (tab.value === 'sources') sources.value = (await remote<{ items: Row[] }>('GET', 'sources?limit=200')).items
  if (tab.value === 'workers') { const r = await remote<{ items: Worker[]; settings_schema: Schema }>('GET', 'workers'); workers.value = r.items; workerSchema.value = r.settings_schema }
  if (tab.value === 'settings') settings.value = (await remote<{ items: Setting[] }>('GET', 'settings')).items
  if (tab.value === 'subscriptions') subscriptions.value = (await remote<{ items: Row[] }>('GET', 'subscriptions')).items
  if (tab.value === 'credentials') credentials.value = (await remote<{items:Row[]}>('GET','credentials')).items
  if (tab.value === 'events') { const [list, sync, evidence] = await Promise.all([remote<{items:Row[]}>('GET',eventQuery()),http.get<Row>('/admin/sightcore/sync'),http.get<{items:Row[]}>('/admin/sightcore/evidence')]); events.value=list.items; syncState.value=sync.data; evidenceState.value=evidence.data.items }
  if (tab.value === 'releases') releases.value = (await http.get<{ items: Row[] }>('/admin/sightcore/releases')).data.items
}
async function selectTab(id: string) { await router.replace({ query: { ...route.query, tab: id } }); await run(loadTab) }
async function saveConnection() { await run(async () => { const data: Record<string, unknown> = { base_revision: connection.value.revision, enabled: connectForm.enabled, base_url: connectForm.base_url, lease_seconds: connectForm.lease_seconds, request_timeout_seconds: connectForm.request_timeout_seconds, upload_timeout_seconds: connectForm.upload_timeout_seconds }; if (connectForm.callback_secret) data.callback_secret = connectForm.callback_secret; if (connectForm.service_token) data.service_token = connectForm.service_token; if (connectForm.admin_token || connectForm.clear_admin_token) data.admin_token = connectForm.clear_admin_token ? '' : connectForm.admin_token; await http.put('/admin/sightcore/connection', data); connectForm.service_token = ''; connectForm.admin_token = ''; connectForm.callback_secret = ''; await refresh(); message.value = '连接配置已保存到 Owl 数据库；可达性与能力以读取结果为准' }) }
async function bind() { await run(async () => { await http.post(`/admin/sightcore/channels/${encodeURIComponent(bindChannel.value.trim())}/bind`); bindChannel.value = ''; await refresh(); message.value = '宿主映射已保存，尚未切换正式告警' }) }
function sourceBinding(source: Row) { return bindings.value.find(b => b.source_id === source.id && !b.deleted_at) }
function open(kind: string, label: string, schema: Schema, value: Json, row: Row = {}) { dialog.value = kind; title.value = label; formSchema.value = schema; form.value = JSON.parse(JSON.stringify(value)) as Json; selected.value = row; error.value = ''; confirmAction.value = false }
function newModel() { const schema = caps.value?.management_schemas.model_create; if (!schema) return; weights.value = undefined; open('model', '登记不可变模型版本', schema, initial(schema)) }
function modelParameters(row: Row) { const schema = caps.value?.runtime_parameters_schema; if (schema) open('parameters', '模型默认运行参数', schema, row.parameters || {}, row) }
async function modelAction(row: Row, name: string) { await run(async () => { actionImpact.value = await remote<Row>('GET', `models/${row.id}/references`); actionName.value = name; releaseKey = crypto.randomUUID(); open('action', `模型操作：${name}`, {}, {}, row) }) }
function confirmScene(row: Row) { open('scene', '确认视场变化并暂停旧区域分析', {}, {}, row) }
async function sourceEdit(row: Row) { await run(async () => { if (background.value) URL.revokeObjectURL(background.value); background.value = ''; const data = await remote<Row>('GET', `sources/${row.id}/config`); configState.value = data; draftBase.value = Number(data.draft_revision); const schema = caps.value?.source_config_schema; if (!schema) return; open('source', `${row.name} · 分析配置`, schema, data.draft || { schema_version: 'ai.source.v1', enabled: false, source: { stream_ref: row.stream_ref || 'default', scene_revision: Number(row.scene_revision) }, schedule: { mode: 'always', timezone: 'Asia/Shanghai' }, regions: [], tasks: [] }, row) }) }
function editWorker(worker: Worker) { workerEnabled.value = worker.desired_enabled; open('worker', `Worker ${worker.id} · 参数和维护`, workerSchema.value, worker.settings, { id: worker.id, settings_revision: worker.settings_revision }) }
function editSetting(setting: Setting) { open('setting', `配置：${setting.key}`, setting.schema, setting.value, { key: setting.key, revision: setting.revision }) }
function newSubscription(row?: Row) { const schema = caps.value?.management_schemas.subscription; if (!schema) return; const value = row ? { ...row, base_revision: row.revision, url: '' } : initial(schema); if (row) for (const key of Object.keys(value as Row)) if (!schema.properties?.[key]) delete (value as Row)[key]; open('subscription', row ? '更新订阅（须重新填写回调地址）' : '新增事件订阅', schema, value, row || { id: crypto.randomUUID() }) }
async function openRelease(row: Row, action: string) { await run(async () => { const state = await remote<Row>('GET', `sources/${row.id}/config`); configState.value = state; releaseAction.value = action; legacyIsolated.value = false; legacyIsolationNote.value = ''; releaseKey = crypto.randomUUID(); open('release', `${row.name} · ${action}`, {}, { target_revision: 1 }, row) }) }
async function submit() { await run(async () => {
  const row = selected.value
  if (dialog.value === 'model') {
    const out = await remote<Row>('POST', 'models', form.value)
    dialog.value = ''
    // 登记后上传独立进行，失败保留 draft 以便同版本续传，不偷偷创建新版本。
    if (weights.value) { const file = new FormData(); file.append('file', weights.value); await remote('POST', `models/${out.id}/artifact`, file) }
    message.value = '模型已登记/上传，仍需上传固定样本并执行实际验证'
  } else if (dialog.value === 'parameters') { await remote('PUT', `models/${row.id}/parameters`, { base_revision: row.parameters_revision, parameters: form.value }); message.value = '默认参数已保存；已发布任务继续使用原冻结参数，需新发布才应用' }
  else if (dialog.value === 'worker') { await remote('PUT', `workers/${row.id}`, { base_revision: row.settings_revision, enabled: workerEnabled.value, settings: form.value }); message.value = 'Worker 期望已保存，等待监督进程确认实际参数及运行状态' }
  else if (dialog.value === 'setting') { await remote('PUT', `settings/${row.key}`, { base_revision: row.revision, value: form.value }); message.value = '配置已保存，请查看生效方式与实际状态' }
  else if (dialog.value === 'source') { await remote('PUT', `sources/${row.id}/config`, { base_revision: draftBase.value, config: form.value }); message.value = '草稿已保存到 SightCore，未发布到正式任务' }
  else if (dialog.value === 'subscription') { const result = await remote<Row>('PUT', `subscriptions/${row.id}`, form.value); if (result.secret) showSecret(String(result.secret), '签名密钥仅返回一次，请交由接收方安全保管') }
  else if (dialog.value === 'action') { if (!confirmAction.value) throw new Error('请先确认影响范围'); if (actionName.value === 'delete_artifact') { detail.value = await remote<Row>('DELETE', `models/${row.id}/artifact`); detailTitle.value = '权重逻辑删除与物理回收状态'; message.value = '删除请求已提交；请通过工件状态确认物理回收结果' } else { operation.value = await remote<Row>('POST', `models/${row.id}/actions`, { action: actionName.value }, releaseKey); message.value = '持久模型操作已受理，实际结果请查询操作详情' } }
  else if (dialog.value === 'preview_request') { await endPreview(); const out = await remote<Row>('POST', `sources/${row.id}/previews`, form.value); previewSource.value = String(row.id); previewState.value = out; previewError.value = ''; void pollPreview(String(out.id)) }
  else if (dialog.value === 'scene') { if (!confirmAction.value) throw new Error('请确认视场变化对当前分析的影响'); await remote('PUT', `sources/${row.id}/scene`, { base_scene_revision: Number(row.scene_revision) }); message.value = '视场版本已递增，旧区域不再有效；请重画或确认区域，保存并重新发布' }
  else if (dialog.value === 'worker_rotate') { if (!confirmAction.value) throw new Error('请先确认旧 Worker 的停止与凭据替换影响'); const out = await remote<Row>('POST', `workers/${row.id}/rotate-credential`, form.value); showSecret(String(out.token), `旧身份已撤销，新 Worker 最早在 ${out.credential_not_before} 连接。请由部署运维替换 secret，本操作不会远程启动进程。`) }
  else if (dialog.value === 'credential') { const out = await remote<Row>('POST', 'credentials', form.value); showSecret(String(out.token), '新凭据仅显示一次；先更新平台连接并确认新身份可用，再撤销旧凭据') }
  else if (dialog.value === 'revoke_credential') { if (!confirmAction.value) throw new Error('请先确认撤销影响'); await remote('DELETE', `credentials/${row.id}`); message.value = '凭据已撤销' }
  else if (dialog.value === 'rotate_secret') { const out = await remote<Row>('POST', `subscriptions/${row.id}/rotate-secret`, form.value); showSecret(String(out.secret), '新签名密钥仅显示一次，请更新接收方；宽限期内旧新签名共存') }
  else if (dialog.value === 'release') {
    if (!confirmAction.value) throw new Error('请先确认正式任务切换影响')
    const binding = sourceBinding(row); if (!binding) throw new Error('未找到宿主通道映射')
    await http.post(`/admin/sightcore/channels/${encodeURIComponent(binding.channel_id)}/releases`, { action: releaseAction.value, base_revision: Number(configState.value.base_revision || 0), draft_revision: Number(configState.value.draft_revision || 0), target_revision: Number((form.value as Row).target_revision || 1), base_generation: Number(row.run_generation || 0), policy: { ...policy }, legacy_isolated: legacyIsolated.value, legacy_isolation_note: legacyIsolationNote.value }, { headers: { 'Idempotency-Key': releaseKey } })
    message.value = '宿主策略与切换操作已入库；请在发布与迁移页确认实际结果'
  }
  dialog.value = ''; weights.value = undefined; await refresh()
}) }
function showSecret(value: string, note: string) { secret.value = value; oneTimeNotice.value = note }
async function registerWorker() { open('registerWorker', '登记单节点 Worker', { type: 'object', properties: { worker_id: { type: 'string', minLength: 1, maxLength: 100 } } }, { worker_id: 'local-worker' }) }
async function createWorker() { await run(async () => { const out = await remote<Row>('POST', 'workers', form.value); dialog.value = ''; showSecret(String(out.token), 'Worker 专用令牌仅返回一次，须注入 Worker secret 文件；网页不能在基础设施停止时远程启动进程'); await refresh() }) }
async function chooseWeights(event: Event) { await run(async () => { const file = (event.target as HTMLInputElement).files?.[0]; if (!file) return; if (file.size > 536870912) throw new Error('单模型最多 512 MiB'); weights.value = file; const hash = CryptoJS.algo.SHA256.create(); for (let offset = 0; offset < file.size; offset += 4 * 1024 * 1024) { const bytes = new Uint8Array(await file.slice(offset, offset + 4 * 1024 * 1024).arrayBuffer()); const words: number[] = []; for (let n = 0; n < bytes.length; n++) words[n >>> 2] = (words[n >>> 2] || 0) | bytes[n]! << (24 - (n % 4) * 8); hash.update(CryptoJS.lib.WordArray.create(words, bytes.length)) }; const digest = hash.finalize().toString(CryptoJS.enc.Hex); form.value = { ...(form.value as Row), sha256: digest, size_bytes: file.size }; message.value = '已在浏览器计算工件摘要，未上传文件' }) }
async function upload(row: Row, kind: string, event: Event) { await run(async () => { const file = (event.target as HTMLInputElement).files?.[0]; if (!file) return; if (kind === 'validation-sample' && file.size > 8 * 1024 * 1024) throw new Error('验证图片最多 8 MiB'); const data = new FormData(); data.append('file', file); await remote('POST', `models/${row.id}/${kind}`, data); await refresh(); message.value = '上传已保存，实际验证仍需执行验证操作' }); (event.target as HTMLInputElement).value = '' }
async function inspect(path: string, label: string) { await run(async () => { detail.value = await remote<Row>('GET', path); detailTitle.value = label }) }
async function loadBackground() { await run(async () => { const binding = sourceBinding(selected.value); if (!binding) throw new Error('宿主映射不存在'); const res = await http.get<Blob>(`/channels/${encodeURIComponent(binding.channel_id)}/snapshot`, { responseType: 'blob' }); if (background.value) URL.revokeObjectURL(background.value); background.value = URL.createObjectURL(res.data) }) }
async function validateDraft() { await run(async () => { detail.value = await remote<Row>('POST', `sources/${selected.value.id}/validate`, form.value); detailTitle.value = '静态配置校验结果（不是实际推理验证）' }) }
async function preview(row: Row) { await run(async () => { const state = await remote<Row>('GET', `sources/${row.id}/config`); const schema = caps.value?.management_schemas.preview; if (!schema) return; open('preview_request', '短时无告警预览', schema, { ...(initial(schema) as Row), draft_revision: Number(state.draft_revision) }, row) }) }
async function endPreview() { const previous = previewState.value; const source = previewSource.value; previewState.value = undefined; previewFrames.value = []; if (previewTimer) clearTimeout(previewTimer); if (previewExpiryTimer) clearTimeout(previewExpiryTimer); if (previous?.id && source) { try { await remote('DELETE', `sources/${source}/previews/${previous.id}`) } catch { previewError.value = '取消请求未确认，Worker 将按短时预览到期时间回收' } } }
async function pollPreview(id: string) {
  if (String(previewState.value?.id) !== id) return
  try {
    const out = await remote<Row>('GET', `sources/${previewSource.value}/previews/${id}/results`)
    if (String(previewState.value?.id) !== id) return
    previewState.value = out; previewFrames.value = (out.frames as Row[] || []); previewError.value = ''
    if (previewExpiryTimer) clearTimeout(previewExpiryTimer)
    if (previewFrames.value.length) previewExpiryTimer = setTimeout(() => { previewFrames.value = [] }, Math.min(...previewFrames.value.map(f => Number(f.valid_for_ms))))
    if (['expired','cancelled','failed'].includes(String(out.status))) return
  } catch (e) { if (String(previewState.value?.id) !== id) return; previewFrames.value = []; previewError.value = '预览结果暂不可达，旧画面已清除；到期自动释放资源' }
  if (String(previewState.value?.id) === id && Date.now() < Date.parse(String(previewState.value?.expires_at))) previewTimer = setTimeout(() => { void pollPreview(id) }, 700)
}
function rotateWorker(worker: Worker) { const schema = caps.value?.management_schemas.worker_credential_rotate; if (schema) open('worker_rotate', '轮换 Worker 专用凭据', schema, { base_epoch: worker.epoch }, { id: worker.id }) }
async function migrationPreview(row: Row) { await run(async () => { const binding = sourceBinding(row); if (!binding) throw new Error('宿主映射不存在'); detail.value = (await http.get<Row>(`/admin/sightcore/channels/${encodeURIComponent(binding.channel_id)}/migration-preview`)).data; detailTitle.value = '只读迁移预览 · 请核对旧配置与新平台草稿' }) }
function newCredential() { const schema = caps.value?.management_schemas.credential; if (schema) open('credential', '签发最小权限服务凭据', schema, initial(schema)) }
function revokeCredential(row: Row) { open('revoke_credential', '撤销服务凭据', {}, {}, row) }
function rotateSecret(row: Row) { const schema = caps.value?.management_schemas.rotate_secret; if (schema) open('rotate_secret', '轮换订阅签名密钥', schema, { ...(initial(schema) as Row), base_revision: Number(row.revision) }, row) }
async function refreshOperation() { if (operation.value) await run(async () => { operation.value = await remote<Row>('GET', `operations/${operation.value?.operation_id}`) }) }
function observed(value: Json | undefined) { return value === null || value === undefined ? '—' : typeof value === 'object' ? JSON.stringify(value) : String(value) }
function resetImage() { if (imageURL.value) URL.revokeObjectURL(imageURL.value); imageURL.value = '' }
async function evidenceImage(row: Row) { await run(async () => { resetImage(); const items = Array.isArray(row.evidence) ? row.evidence as Row[] : []; const item = items.find(e => e.kind === 'annotated' && e.state === 'ready') || items.find(e => e.state === 'ready'); if (!item) throw new Error('图片未生成或已缺失，请查看工件状态'); const res = await http.get<Blob>(`/admin/sightcore/remote/v1/artifacts/${item.artifact_id}`, { responseType: 'blob' }); imageURL.value = URL.createObjectURL(res.data); detailTitle.value = `${row.target_code} · 同帧证据` }) }
onMounted(refresh)
onBeforeUnmount(() => { void endPreview(); resetImage(); if (background.value) URL.revokeObjectURL(background.value) })
</script>

<template>
  <section class="sc-page">
    <header class="sc-header"><div><h1>AI 分析管理</h1><p>配置保存到 SightCore；通道映射、宿主策略与切换记录保存到 Owl。</p></div><button class="btn" :disabled="busy || loading" @click="run(refresh)">{{ loading ? '读取中…' : '刷新实际状态' }}</button></header>
    <nav class="sc-tabs" aria-label="AI 管理栏目"><button v-for="item in tabs" :key="item.id" class="btn" :class="{ active: tab === item.id }" :aria-current="tab === item.id ? 'page' : undefined" :disabled="busy" @click="selectTab(item.id)">{{ item.label }}</button></nav>
    <p v-if="error" class="sc-error" role="alert">{{ error }}</p><p v-if="message" class="sc-success" role="status">{{ message }}</p>
    <p v-if="!connection.enabled && tab !== 'connection'" class="sc-note">尚未启用平台连接。请先在“平台连接”页登记地址及服务凭据。</p>

    <form v-if="tab === 'connection'" class="sc-panel sc-form" @submit.prevent="saveConnection">
      <h2>服务连接 <small>版本 {{ connection.revision }}</small></h2><label><input v-model="connectForm.enabled" type="checkbox">启用连接</label>
      <label>服务地址<input v-model="connectForm.base_url" class="sc-control" required placeholder="https://sightcore.example.com"></label>
      <label>服务令牌（{{ connection.service_token_configured ? '已配置，留空保持' : '未配置' }}）<input v-model="connectForm.service_token" class="sc-control" type="password" autocomplete="new-password"></label>
      <label>平台管理令牌（用于 Worker 管理；{{ connection.admin_token_configured ? '已配置' : '未配置' }}）<input v-model="connectForm.admin_token" class="sc-control" type="password" autocomplete="new-password"></label>
      <label><input v-model="connectForm.clear_admin_token" type="checkbox">清除已存平台管理令牌</label>
      <label>本机接收回调签名密钥（留空保持；由订阅创建/轮换后复制，当前{{ connection.callback_secret_configured ? '已配置' : '未配置' }}）<input v-model="connectForm.callback_secret" class="sc-control" type="password" autocomplete="new-password" minlength="32"></label><p class="sc-note">Owl 回调路径：/integrations/sightcore/events。也有持久游标补拉，回调失败不代表事件丢失。</p>
      <label>媒体授权租约（秒）<input v-model.number="connectForm.lease_seconds" class="sc-control" type="number" min="30" max="3600" required></label>
      <label>控制请求超时（秒）<input v-model.number="connectForm.request_timeout_seconds" class="sc-control" type="number" min="3" max="60" required></label>
      <label>模型上传超时（秒）<input v-model.number="connectForm.upload_timeout_seconds" class="sc-control" type="number" min="30" max="3600" required></label><p class="sc-note">令牌由宿主后端加密入库，浏览器仅使用现有 Owl 管理员身份。主加密密钥及数据库首次连接属于部署引导。停用连接后不会伪报任务已经停止，Worker 将按控制与媒体租约收敛。</p>
      <button class="btn btn-primary" :disabled="busy">保存连接</button>
    </form>

    <template v-if="connection.enabled">
      <div v-if="tab === 'sources'" class="sc-panel">
        <form class="sc-toolbar" @submit.prevent="bind"><input v-model="bindChannel" class="sc-control" required placeholder="输入现有 Owl 通道内部 ID" aria-label="通道 ID"><button class="btn btn-primary" :disabled="busy">登记宿主映射</button></form>
        <p class="sc-note">草稿与短时预览不切换旧正式告警。正式发布会冻结宿主策略并确认旧任务停止；区域坐标以原视频归一化坐标为准。</p>
        <div class="sc-table-wrap"><table class="data-table"><thead><tr><th>视频源 / 通道</th><th>期望 / 已应用</th><th>实际状态</th><th>操作</th></tr></thead><tbody><tr v-for="row in sources" :key="String(row.id)"><td>{{ row.name }}<small>{{ sourceBinding(row)?.channel_id || '尚无宿主映射' }}</small><small>{{ row.id }}</small></td><td>{{ row.desired_revision ?? '—' }} / {{ row.applied_revision ?? '—' }}<small>草稿 {{ row.draft_revision }} · 代次 {{ row.run_generation }}</small></td><td>{{ row.status }}<small>观测 {{ row.observed_at || '尚无' }}</small><small>{{ sourceBinding(row)?.last_error }}</small></td><td><div class="sc-actions"><button class="btn" :disabled="busy || !sourceBinding(row)" @click="confirmScene(row)">标记视场变化</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="sourceEdit(row)">配置任务与区域</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="migrationPreview(row)">新旧迁移预览</button><button class="btn" :disabled="busy" @click="inspect(`sources/${row.id}/config`, '实际生效配置与冻结模型参数')">有效配置</button><button class="btn" :disabled="busy || !Number(row.draft_revision)" @click="preview(row)">短时预览</button><button class="btn" :disabled="busy" @click="inspect(`sources/${row.id}/status`, '源实际状态')">状态</button><button class="btn" :disabled="busy" @click="inspect(`sources/${row.id}/revisions`, '不可变发布历史')">历史</button><button class="btn btn-primary" :disabled="busy || !sourceBinding(row)" @click="openRelease(row, 'publish')">发布</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="openRelease(row, 'disable')">停用</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="openRelease(row, 'rollback')">配置回退</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="openRelease(row, 'restore_legacy')">恢复旧 AI</button><button class="btn" :disabled="busy || !sourceBinding(row)" @click="openRelease(row, 'delete')">删除并留墓碑</button></div></td></tr></tbody></table></div><p v-if="!sources.length">尚无视频源。请先登记宿主通道映射。</p>
      </div>

      <div v-if="tab === 'models'" class="sc-panel"><div class="sc-toolbar"><h2>不可变模型版本</h2><button class="btn btn-primary" :disabled="busy || !caps" @click="newModel">登记/上传模型</button></div><p class="sc-note">首版提供 YOLOX ONNX CPU 适配；验证会加载固定样本执行真实推理。模型版本、运行实例、分析任务分别管理。</p>
        <article v-for="row in models" :key="String(row.id)" class="sc-card"><h3>{{ row.name }} · {{ row.version }} <span class="sc-badge">{{ row.state }}</span></h3><small>{{ row.id }} · {{ row.sha256 }}</small><p>允许新绑定：{{ row.enabled ? '是' : '否' }} · 预加载期望：{{ row.preload_desired ? '是' : '否' }} · 参数版本 {{ row.parameters_revision }}</p><div class="sc-actions"><label v-if="!row.artifact_id" class="btn">上传权重<input type="file" accept=".onnx" :disabled="busy" @change="upload(row, 'artifact', $event)"></label><label class="btn">上传验证图片<input type="file" accept="image/jpeg,image/png" :disabled="busy" @change="upload(row, 'validation-sample', $event)"></label><button v-for="action in ['validate', 'load', 'unload', 'restart', 'enable', 'disable', 'retire', 'delete_artifact']" :key="action" class="btn" :disabled="busy" @click="modelAction(row, action)">{{ ({ validate:'验证',load:'加载/启动',unload:'卸载',restart:'重启实例',enable:'允许绑定',disable:'禁止新绑定',retire:'退役',delete_artifact:'删除退役权重' } as Record<string,string>)[action] }}</button><button class="btn" :disabled="busy" @click="modelParameters(row)">运行参数</button><button class="btn" :disabled="busy" @click="inspect(`models/${row.id}`, '能力与验证详情')">验证详情</button><button v-if="row.artifact_id" class="btn" :disabled="busy" @click="inspect(`artifacts/${row.artifact_id}/status`, '权重实际存储状态')">权重状态</button><button class="btn" :disabled="busy" @click="inspect(`models/${row.id}/references`, '共享引用影响范围')">引用</button></div></article><p v-if="!models.length">尚未登记模型。</p>
      </div>

      <div v-if="tab === 'workers'" class="sc-panel"><div class="sc-toolbar"><h2>监督 Worker</h2><button class="btn" :disabled="busy || workers.length > 0" @click="registerWorker">登记单节点 Worker</button></div>
        <article v-for="worker in workers" :key="worker.id" class="sc-card"><h3>{{ worker.id }} · {{ worker.stale ? '失联 / 遥测已过期' : worker.status }}</h3><p>心跳时间：{{ worker.heartbeat_at || '从未连接' }} · 期望：{{ worker.desired_enabled ? '运行' : '维护' }} · 保存参数版本 {{ worker.settings_revision }} / 已应用 {{ observed(worker.observation.settings_revision) }}</p><p v-if="worker.stale" class="sc-error">以下为历史观测，不能作为当前零负载或健康证明。基础设施未启动时需通过部署运维恢复。</p>
          <dl class="sc-metrics"><div v-for="key in ['software_version','cpu_percent','memory_bytes','disk_free_bytes','queue_length','oldest_pending_seconds','journal_bytes','restart_counts','hardware','delivery_failures','last_error_code']" :key="key"><dt>{{ key }}</dt><dd>{{ observed(worker.observation[key]) }}</dd></div></dl>
          <button class="btn" :disabled="busy" @click="editWorker(worker)">维护开关与运行参数</button><button class="btn" :disabled="busy" @click="rotateWorker(worker)">轮换专用凭据</button><details><summary>承载实例、任务、最近成功推理与脱敏日志</summary><pre>{{ JSON.stringify({ instances: worker.observation.instances, tasks: worker.observation.tasks, sources: worker.observation.sources, logs: worker.observation.logs }, null, 2) }}</pre></details>
        </article><p v-if="!workers.length">尚无 Worker。登记只签发专用凭据，不会启动服务器进程。</p>
      </div>

      <div v-if="tab === 'settings'" class="sc-panel"><h2>数据库权威配置</h2><p class="sc-note">图片/元数据/告警开关在各分析任务内配置。带框视频文件、服务端带框实时流暂不支持，未提供假可用开关。</p><article v-for="item in settings" :key="item.key" class="sc-card"><h3>{{ item.key }} · 版本 {{ item.revision }}</h3><pre>{{ JSON.stringify(item.value, null, 2) }}</pre><p>{{ observed(item.application) }}</p><button class="btn" :disabled="busy" @click="editSetting(item)">配置参数</button></article></div>
      <div v-if="tab === 'subscriptions'" class="sc-panel"><div class="sc-toolbar"><h2>签名事件订阅</h2><button class="btn btn-primary" :disabled="busy || !caps" @click="newSubscription()">新增订阅</button></div><article v-for="row in subscriptions" :key="String(row.id)" class="sc-card"><h3>{{ row.name }} · {{ row.enabled ? '启用' : '停用' }}</h3><small>{{ row.id }} · 版本 {{ row.revision }}</small><pre>{{ JSON.stringify({ source_ids: row.source_ids, filters: row.filters, retry_settings: row.retry_settings }, null, 2) }}</pre><button class="btn" :disabled="busy" @click="newSubscription(row)">修改设置</button><button class="btn" :disabled="busy" @click="rotateSecret(row)">轮换签名密钥</button><button class="btn" :disabled="busy" @click="inspect(`subscriptions/${row.id}/deliveries`, '持久投递结果')">投递记录</button></article></div>
      <div v-if="tab === 'credentials'" class="sc-panel"><div class="sc-toolbar"><h2>服务凭据与轮换</h2><button class="btn btn-primary" :disabled="busy || !caps" @click="newCredential">签发服务凭据</button></div><p class="sc-note">浏览器只在签发时显示一次新令牌。先保存新平台连接并验证，再撤销旧凭据；Worker 专用凭据通过 Worker 管理签发。</p><article v-for="row in credentials" :key="String(row.id)" class="sc-card"><h3>{{ row.label }} · {{ row.enabled ? '有效' : '已撤销' }}</h3><small>{{ row.id }}</small><pre>{{ JSON.stringify({scopes:row.scopes,source_ids:row.source_ids},null,2) }}</pre><button class="btn" :disabled="busy || !row.enabled" @click="revokeCredential(row)">撤销</button></article></div>
      <div v-if="tab === 'events'" class="sc-panel"><h2>AI 图片事件</h2><form class="sc-event-filter" @submit.prevent="run(loadTab)"><label v-for="key in ['source_id','model_version_id','target_code','region_id','rule_id','task_id','status'] as const" :key="key">{{ key }}<input v-model="eventFilter[key]" class="sc-control" :aria-label="key"></label><label>开始时间（含）<input v-model="eventFilter.started_after" class="sc-control" type="datetime-local"></label><label>结束时间（不含）<input v-model="eventFilter.started_before" class="sc-control" type="datetime-local"></label><button class="btn" :disabled="busy">筛选事件</button></form><p>宿主事件同步：{{ syncState.status }} · 最近成功 {{ syncState.last_success_at || '尚无' }} · {{ syncState.last_error }}</p><details><summary>宿主图片转存状态</summary><pre>{{ JSON.stringify(evidenceState, null, 2) }}</pre></details><p class="sc-note">仅展示有权限的 AI 事件。证据来自同一次推理帧，图片可单独过期；检测置信度不代表识别准确率。</p><div class="sc-table-wrap"><table class="data-table"><thead><tr><th>目标 / 事件</th><th>状态 / 序号</th><th>源 / 发生时间</th><th>查看</th></tr></thead><tbody><tr v-for="row in events" :key="String(row.incident_id)"><td>{{ row.target_code }}<small>{{ row.incident_id }}</small></td><td>{{ row.status }} / {{ row.sequence }}</td><td>{{ row.source_id }}<small>{{ row.occurred_at }}</small></td><td><button class="btn" :disabled="busy" @click="evidenceImage(row)">同帧图片</button><button class="btn" :disabled="busy" @click="inspect(`events/${row.incident_id}`, '事件变化与配置引用')">详情</button></td></tr></tbody></table></div></div>
      <div v-if="tab === 'releases'" class="sc-panel"><h2>持久发布与新旧迁移</h2><p class="sc-note">waiting/retrying 表示尚未确认成功；新旧服务不可达时保留隔离，不自动恢复成双告警。</p><article v-for="row in releases" :key="String(row.id)" class="sc-card"><h3>{{ row.action }} · {{ row.status }}</h3><p>通道 {{ row.channel_id }} · {{ row.created_at }} · {{ row.last_error }}</p><small>宿主发布 {{ row.id }} · 远端操作 {{ row.operation_id || '尚未受理' }}</small><button v-if="row.operation_id" class="btn" :disabled="busy" @click="inspect(`operations/${row.operation_id}`, '远端实际操作结果')">操作详情</button></article><h3>宿主映射与隔离状态</h3><pre>{{ JSON.stringify(bindings, null, 2) }}</pre></div>
    </template>

    <aside v-if="operation" class="sc-panel"><h3>最近模型操作：{{ operation.status }}</h3><p>{{ operation.operation_id }}</p><pre>{{ JSON.stringify(operation.result, null, 2) }}</pre><button class="btn" :disabled="busy" @click="refreshOperation">查询实际结果</button></aside>
    <ModalDialog :open="!!dialog" :title="title" size="wide" scroll-body @close="!busy && (dialog = '')"><form id="sc-edit" class="sc-form" @submit.prevent="dialog === 'registerWorker' ? createWorker() : submit()">
      <p v-if="error" class="sc-error" role="alert">{{ error }}</p>
      <template v-if="dialog === 'model'"><label>可选权重文件（自动计算摘要与大小）<input type="file" accept=".onnx" :disabled="busy" @change="chooseWeights"></label><p>权重与清单为不可变版本。上传完成后仍需固定样本验证。</p></template>
      <template v-if="dialog === 'source'"><p>模型可选项仅包含允许绑定的 ready 版本；规则目标编码须来自对应模型清单，区域使用归一化原始画面坐标。保存仅修改草稿。</p><details><summary>可用模型目标与原生视场</summary><pre>{{ JSON.stringify(models.map(m => ({ id:m.id, name:m.name, manifest:m.manifest })), null, 2) }}</pre></details><button type="button" class="btn" :disabled="busy" @click="loadBackground">读取宿主最近样本</button><RegionEditor :model-value="(form as Row).regions || []" :background="background" @update:model-value="form = { ...(form as Row), regions: $event }" /><button type="button" class="btn" :disabled="busy" @click="validateDraft">静态校验当前草稿</button></template>
      <template v-if="dialog === 'worker_rotate'"><p>旧令牌立即失效，实际 Worker 将在控制/媒体租约内停止。新身份必须等待 300 秒隔离窗口；此操作不启动服务器。</p><label><input v-model="confirmAction" type="checkbox">确认轮换并由部署运维替换 Worker secret</label></template><label v-if="dialog === 'worker'"><input v-model="workerEnabled" type="checkbox">允许 Worker 执行任务（取消将维护停工，等待实际确认）</label>
      <template v-if="dialog === 'scene'"><p>摄像头转向、裁剪或安装位置变化后，原区域不能继续作为告警依据。此操作将递增视场版本并停止旧配置分析；必须重新确认区域和发布。</p><label><input v-model="confirmAction" type="checkbox">确认当前画面基准已变化</label></template>
      <template v-else-if="dialog === 'revoke_credential'"><p>将撤销凭据 {{ selected.label }}（{{ selected.id }}）。请先确认所有调用方已经使用新凭据。</p><label><input v-model="confirmAction" type="checkbox">确认撤销此凭据</label></template><template v-else-if="dialog === 'action'"><p>作用于模型版本 {{ selected.id }}。卸载/重启会校验共享任务引用；禁止新绑定不等于停止现有任务。</p><pre>{{ JSON.stringify(actionImpact, null, 2) }}</pre><label><input v-model="confirmAction" type="checkbox">已确认影响范围并执行 {{ actionName }}</label></template>
      <template v-else-if="dialog === 'release'"><p>通道 {{ sourceBinding(selected)?.channel_id }} · 操作 {{ releaseAction }}。此操作影响正式分析；远端停止未确认前不会解除旧任务隔离。</p><label v-if="releaseAction === 'rollback'">目标不可变配置版本<input v-model.number="(form as Row).target_revision" class="sc-control" type="number" min="1" required></label><fieldset v-if="releaseAction === 'publish' || releaseAction === 'rollback'"><legend>本次发布冻结的宿主业务策略</legend><label><input v-model="policy.notify_open" type="checkbox">激活时发送宿主开放平台通知</label><label><input v-model="policy.notify_active" type="checkbox">激活更新时通知</label><label><input v-model="policy.notify_closed" type="checkbox">结束时通知</label><label><input v-model="policy.copy_images" type="checkbox">异步转存证据图片</label><p>首版不新增 AI 录像能力；现有宿主持续录像配置保持原有语义。</p></fieldset><fieldset><legend>旧 AI 隔离条件</legend><label><input v-model="legacyIsolated" type="checkbox">旧 AI 从未部署，或已由管理员在基础设施侧确认停止并隔离</label><label v-if="legacyIsolated">隔离依据（将永久记录到本次发布）<input v-model="legacyIsolationNote" class="sc-control" minlength="6" maxlength="1000" required></label><p>默认通过旧服务停止 RPC 确认。只有实际满足上述条件时才能人工确认；旧服务不可达本身不等于已停止。</p></fieldset><label><input v-model="confirmAction" type="checkbox" required>已确认影响范围并提交持久操作</label></template>
      <SchemaField v-else :schema="formSchema" :root="formSchema" :model-value="form" :choices="choices" @update:model-value="form = $event" />
    </form><template #footer><button class="btn" :disabled="busy" @click="dialog = ''">取消</button><button class="btn btn-primary" form="sc-edit" :disabled="busy" type="submit">{{ busy ? '处理中…' : '提交并保存' }}</button></template></ModalDialog>
    <ModalDialog :open="!!previewState" title="短时无告警预览 · 实际推理" size="wide" scroll-body @close="endPreview"><p>状态 {{ previewState?.status }} · 到期 {{ previewState?.expires_at }}。退出或到期后回收；预览不产生正式告警。以下样本与检测结果共享 frame_id，未显示浏览器实时叠框。</p><p v-if="previewError" class="sc-error">{{ previewError }}</p><img v-if="previewImage" :src="previewImage" alt="本次预览推理对应的临时样本" class="sc-evidence"><p v-if="!previewFrames.length">暂无有效结果或结果已过期；请检查模型、授权、有效帧与 Worker 状态。</p><article v-for="frame in previewFrames" :key="String(frame.task_id)"><h3>任务 {{ frame.task_id }} · frame {{ (frame.frame as Row)?.frame_id }}</h3><pre>{{ JSON.stringify({frame:frame.frame,objects:frame.objects},null,2) }}</pre></article><details><summary>Worker 观测</summary><pre>{{ JSON.stringify(previewState?.observation,null,2) }}</pre></details></ModalDialog>
    <ModalDialog :open="detail !== undefined" :title="detailTitle" size="wide" scroll-body @close="detail = undefined"><pre>{{ JSON.stringify(detail, null, 2) }}</pre></ModalDialog>
    <ModalDialog :open="!!imageURL" :title="detailTitle" size="wide" @close="resetImage"><img :src="imageURL" alt="AI 事件同帧证据图片" class="sc-evidence"></ModalDialog>
    <ModalDialog :open="!!secret" title="一次性凭据" @close="secret = ''"><p>{{ oneTimeNotice }}</p><textarea :value="secret" readonly rows="5" class="sc-control" aria-label="一次性凭据" spellcheck="false" /><template #footer><button class="btn" @click="secret = ''">已安全保存，关闭</button></template></ModalDialog>
  </section>
</template>

<style scoped>
.sc-page{display:grid;gap:16px}.sc-header,.sc-toolbar{display:flex;gap:12px;align-items:center;justify-content:space-between;flex-wrap:wrap}.sc-header h1{font-size:22px;margin:0}.sc-header p,.sc-note{color:var(--muted);line-height:1.7}.sc-tabs,.sc-actions{display:flex;gap:8px;flex-wrap:wrap}.sc-tabs .active{color:var(--blue);background:var(--blue-soft);border-color:var(--blue)}.sc-panel{padding:20px;background:white;border:1px solid var(--line);border-radius:6px}.sc-panel h2{font-size:17px;margin-top:0}.sc-card{border-top:1px solid var(--line);padding:16px 0}.sc-card h3{font-size:15px}.sc-card small,td small{display:block;color:var(--muted);overflow-wrap:anywhere}.sc-form{display:grid;gap:16px}.sc-form>label{display:block}.sc-control{display:block;width:100%;min-height:32px;padding:6px 8px;border:1px solid var(--line);border-radius:4px;margin-top:6px}.sc-toolbar>.sc-control{flex:1;max-width:500px}.sc-error{padding:10px;color:#a61d24;background:#fff1f0;border:1px solid #ffccc7;border-radius:4px;overflow-wrap:anywhere}.sc-success{padding:10px;color:#237804;background:#f6ffed;border:1px solid #b7eb8f;border-radius:4px}.sc-badge{font-size:12px;color:var(--blue)}.sc-table-wrap{overflow:auto}td{vertical-align:top}.sc-actions{max-width:620px}.sc-actions label input[type=file]{max-width:190px;font-size:12px}.sc-metrics{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:12px}.sc-metrics dt{color:var(--muted);font-size:12px}.sc-metrics dd{margin:4px 0;overflow-wrap:anywhere}pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:12px;max-height:480px;overflow:auto;background:#f8fafc;padding:12px;border-radius:4px}.sc-event-filter{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:12px;margin-bottom:16px}.sc-evidence{max-width:100%;height:auto}fieldset{display:grid;gap:10px;border:1px solid var(--line);border-radius:4px;padding:12px}
</style>
