<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Json } from './schema'
interface Region { region_id: string; name: string; polygon: number[][]; excluded: boolean }
const props = defineProps<{ modelValue: Json; background?: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: Json] }>()
const regions = computed(() => (Array.isArray(props.modelValue) ? props.modelValue : []) as unknown as Region[])
const points = ref<number[][]>([]), selected = ref(-1), moving = ref(-1), drawing = ref(false), excluded = ref(false), name = ref('')
const svg = ref<SVGSVGElement>()
function xy(event: PointerEvent) { const rect = svg.value!.getBoundingClientRect(); return [Math.max(0, Math.min(1, (event.clientX - rect.left) / rect.width)), Math.max(0, Math.min(1, (event.clientY - rect.top) / rect.height))].map(n => Math.round(n * 10000) / 10000) }
function update(rows: Region[]) { emit('update:modelValue', rows as unknown as Json) }
function move(event: PointerEvent) { if (moving.value < 0 || selected.value < 0) return; const rows = JSON.parse(JSON.stringify(regions.value)) as Region[]; rows[selected.value]!.polygon[moving.value] = xy(event); update(rows) }
function down(index: number, event: PointerEvent) { if (drawing.value) return; moving.value = index; svg.value?.setPointerCapture(event.pointerId) }
function add() { if (points.value.length < 3) return; const id = `region_${Date.now().toString(36)}_${regions.value.length}`; update([...regions.value, { region_id: id, name: name.value.trim() || `区域 ${regions.value.length + 1}`, excluded: excluded.value, polygon: points.value }]); points.value = []; drawing.value = false; selected.value = regions.value.length }
function edit(key: 'name' | 'region_id' | 'excluded', value: string | boolean) { if (selected.value < 0) return; const rows = JSON.parse(JSON.stringify(regions.value)) as Region[]; Object.assign(rows[selected.value]!, { [key]: value }); update(rows) }
function polygon(value: number[][]) { return value.map(p => `${p[0]! * 1000},${p[1]! * 1000}`).join(' ') }
</script>

<template>
  <fieldset class="sc-region-editor"><legend>基础多边形与排除区</legend><p>坐标范围 0～1。绘制时点击添加顶点；结束后可选择区域并拖动顶点。自交、零面积等由后端再次校验。背景为宿主最近样本，须人工确认仍对应当前视场。</p>
    <div class="sc-region-toolbar"><button type="button" class="btn" :disabled="drawing" @click="drawing = true; points = []; selected = -1">绘制新区域</button><label v-if="drawing">名称<input v-model="name"></label><label v-if="drawing"><input v-model="excluded" type="checkbox">排除区</label><button v-if="drawing" type="button" class="btn" :disabled="points.length < 3" @click="add">完成多边形</button><button v-if="drawing" type="button" class="btn" @click="drawing = false; points = []">取消绘制</button></div>
    <svg ref="svg" viewBox="0 0 1000 1000" preserveAspectRatio="none" role="img" aria-label="归一化检测区域画布" @pointerdown="drawing && points.push(xy($event))" @pointermove="move" @pointerup="moving = -1" @pointercancel="moving = -1">
      <image v-if="background" :href="background" width="1000" height="1000" preserveAspectRatio="none" />
      <g v-for="(region, index) in regions" :key="region.region_id"><polygon :points="polygon(region.polygon)" :class="{ excluded: region.excluded, selected: index === selected }" @pointerdown.stop="selected = index" /><text v-if="region.polygon[0]" :x="region.polygon[0][0]! * 1000" :y="Math.max(25, region.polygon[0][1]! * 1000)">{{ region.name }}</text><template v-if="index === selected"><circle v-for="(point, n) in region.polygon" :key="n" :cx="point[0]! * 1000" :cy="point[1]! * 1000" r="9" @pointerdown.stop="down(n, $event)" /></template></g>
      <polyline v-if="drawing" :points="polygon(points)" fill="none" stroke="#ffd666" stroke-width="4" /><circle v-for="(point, n) in points" :key="n" :cx="point[0]! * 1000" :cy="point[1]! * 1000" r="7" fill="#ffd666" />
    </svg>
    <div class="sc-region-toolbar"><button v-for="(region, index) in regions" :key="region.region_id" type="button" class="btn" @click="selected = index">{{ region.excluded ? '排除' : '包含' }} · {{ region.name }}</button></div>
    <div v-if="selected >= 0 && regions[selected]" class="sc-region-properties"><label>区域编码<input :value="regions[selected]!.region_id" @input="edit('region_id', ($event.target as HTMLInputElement).value)"></label><label>名称<input :value="regions[selected]!.name" @input="edit('name', ($event.target as HTMLInputElement).value)"></label><label><input type="checkbox" :checked="regions[selected]!.excluded" @change="edit('excluded', ($event.target as HTMLInputElement).checked)">排除区</label><button type="button" class="btn" @click="update(regions.filter((_, i) => i !== selected)); selected = -1">删除此区域</button></div>
    <p>键盘或精确坐标编辑可在下方“检测区域”参数表完成。更改被引用编码或删除区域后，须同步调整规则引用。</p>
  </fieldset>
</template>

<style scoped>
.sc-region-editor{border:1px solid var(--line);padding:14px;border-radius:6px;display:grid;gap:12px}.sc-region-editor p{color:var(--muted);line-height:1.7;margin:0}.sc-region-toolbar,.sc-region-properties{display:flex;gap:10px;align-items:center;flex-wrap:wrap}.sc-region-properties label{display:flex;gap:6px;align-items:center}input:not([type=checkbox]){border:1px solid var(--line);padding:5px;max-width:220px}svg{display:block;width:100%;aspect-ratio:16/9;background:#263244;border-radius:4px;touch-action:none}polygon{fill:#1668dc33;stroke:#69b1ff;stroke-width:3;cursor:pointer}polygon.excluded{fill:#ff4d4f33;stroke:#ff7875;stroke-dasharray:8 5}polygon.selected{stroke-width:6}circle{fill:white;stroke:#1668dc;stroke-width:3;cursor:move}text{fill:white;font-size:24px;pointer-events:none;paint-order:stroke;stroke:#263244;stroke-width:4px}
</style>
