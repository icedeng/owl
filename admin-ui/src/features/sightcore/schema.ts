export type Json = null | boolean | number | string | Json[] | { [key: string]: Json }
export interface Schema {
  $ref?: string
  $defs?: Record<string, Schema>
  type?: string
  title?: string
  description?: string
  const?: Json
  default?: Json
  enum?: Json[]
  anyOf?: Schema[]
  properties?: Record<string, Schema>
  items?: Schema
  required?: string[]
  minimum?: number
  maximum?: number
  exclusiveMinimum?: number
  minLength?: number
  maxLength?: number
  minItems?: number
  maxItems?: number
  multipleOf?: number
  pattern?: string
}
export function resolve(schema: Schema, root: Schema): Schema {
  if (schema.$ref) return { ...root.$defs?.[schema.$ref.split('/').pop() || ''], ...schema, $ref: undefined }
  if (schema.anyOf) return resolve(schema.anyOf.find(x => x.type !== 'null') || {}, root)
  return schema
}
export function initial(schema: Schema, root: Schema = schema): Json {
  if (schema.default !== undefined) return JSON.parse(JSON.stringify(schema.default)) as Json
  const value = resolve(schema, root)
  if (value.const !== undefined) return value.const
  if (value.enum?.length) return value.enum[0]!
  if (value.type === 'object') return Object.fromEntries(Object.entries(value.properties || {}).map(([key, item]) => [key, initial(item, root)]))
  if (value.type === 'array') return Array.from({ length: value.minItems || 0 }, () => initial(value.items || {}, root))
  if (value.type === 'boolean') return false
  if (value.type === 'integer' || value.type === 'number') return value.minimum ?? (value.exclusiveMinimum !== undefined ? value.exclusiveMinimum + 0.01 : 0)
  return ''
}
export const labels: Record<string, string> = {
  base_epoch: '当前 Worker 代次', options: '预览选项', duration_seconds: '预览时长（秒）', draft_revision: '草稿版本', include_sample: '返回同帧临时样本', sample_max_width: '样本最长边（像素）', sample_quality: '样本 JPEG 质量', crops: '目标裁剪证据', max_count: '每事件最大裁剪数', max_width: '裁剪最长边（像素）', jpeg_quality: '裁剪 JPEG 质量', task_ids: '限定任务', scopes: '权限范围', label: '凭据名称', grace_seconds: '签名轮换宽限期（秒）', event_receipt_retention_days: '事件去重回执保留天数',
  model_id: '模型编码', version: '版本', name: '名称', sha256: 'SHA-256', size_bytes: '文件字节数', manifest: '模型能力声明', parameters: '运行参数',
  algorithm_id: '算法协议', adapter: '输出适配器', format: '模型格式', input_name: '输入张量名称', input_width: '输入宽度', input_height: '输入高度', output_name: '输出张量名称',
  layout: '张量布局', color: '颜色顺序', dtype: '数据类型', normalization: '归一化方式', resize: '缩放方式', decoded: '输出是否已解码', strides: '检测步长',
  targets: '识别目标', class_id: '类别序号', code: '目标编码', code_source: '代码来源', weights_source: '权重来源', data_source: '训练/验证数据来源及使用限制', license_notes: '许可说明', onnx_opset: 'ONNX Opset', onnx_ir_version: 'ONNX IR 版本',
  threads: '推理线程数', inference_timeout_ms: '推理超时（毫秒）', candidate_confidence: '候选置信度', nms_iou: 'NMS IOU', max_detections: '最大检测数',
  enabled: '启用', schema_version: '配置协议', source: '源信息', stream_ref: '码流标识', scene_revision: '视场版本', schedule: '布防', mode: '模式', timezone: '时区', regions: '检测区域',
  region_id: '区域编码', polygon: '归一化多边形坐标 [x, y]', excluded: '作为排除区', tasks: '分析任务', task_id: '任务编码', model_version_id: '模型版本', execution_profile_id: '执行配置', priority: '优先级（1 最高）',
  sampling: '采样', interval_ms: '采样间隔（毫秒）', max_frame_age_ms: '最大帧年龄（毫秒）', items: '条目', confidence: '置信度阈值', min_width: '最小宽度比例', min_height: '最小高度比例', min_area: '最小面积比例',
  rules: '告警规则', rule_id: '规则编码', type: '类型', target_codes: '目标编码', region_ids: '区域编码', match_point: '区域命中点', min_count: '数量阈值', comparison: '比较方式', consecutive_hits: '连续命中次数',
  max_observation_gap_ms: '最大观测间隔（毫秒）', clear_after_ms: '清除等待（毫秒）', cooldown_ms: '结束后冷却（毫秒）', update_interval_ms: '激活更新间隔（毫秒）',
  outputs: '输出', detections: '实时检测元数据', alarm: '正式告警', snapshot: '证据图片', max_instances: '最大模型实例', max_capture_sessions: '最大采集会话', total_threads: '总线程预算', memory_soft_limit_mb: '内存软限额（MiB）',
  idle_release_seconds: '空闲回收（秒）', capture_timeout_seconds: '采集超时（秒）', reconnect_max_seconds: '最大重连间隔（秒）', journal_quota_bytes: '可靠日志配额（字节）', event_max_age_hours: '事件恢复窗口（小时）',
  restart_backoff_seconds: '重启退避（秒）', model_cache_quota_bytes: '模型缓存配额（字节）', max_sources: '视频源配额', max_tasks: '任务配额', max_model_bytes: '单模型限额（字节）', image_retention_days: '图片保留天数',
  image_hard_retention_days: '图片硬保留天数', transition_retention_days: '变化日志保留天数', idempotency_retention_days: '操作幂等保留天数', artifact_quota_bytes: '工件配额（字节）', heartbeat_timeout_seconds: '心跳失联阈值（秒）',
  max_rule_scopes_per_source: '单源规则作用域上限', max_model_versions: '模型版本配额', max_subscriptions: '订阅配额', media_cidrs: '媒体地址网段', media_ports: '媒体端口', webhook_cidrs: '回调地址网段', webhook_ports: '回调端口',
  base_revision: '基线版本', url: '回调地址', source_ids: '限定视频源（不限定时使用空值）', filters: '订阅过滤', statuses: '事件状态', retry_settings: '重试策略', max_attempts: '最大尝试次数', base_delay_seconds: '初始退避（秒）', max_delay_seconds: '最大退避（秒）', timeout_seconds: '请求超时（秒）',
}
