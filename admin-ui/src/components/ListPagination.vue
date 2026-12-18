<script setup lang="ts">
import { computed, watch } from 'vue'
import { ChevronDown, ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight } from '@lucide/vue'
import { PAGE_SIZES } from '../utils/pagination'

const props = defineProps<{
  label: string
  page: number
  total: number
  disabled?: boolean
}>()
const size = defineModel<number>('size', { required: true })
const emit = defineEmits<{ change: [page: number] }>()
const pageCount = computed(() => Math.max(1, Math.ceil(props.total / size.value)))
const current = computed(() => Math.min(pageCount.value, Math.max(1, props.page)))
const numbers = computed(() => {
  const length = Math.min(5, pageCount.value)
  const start = Math.max(1, Math.min(current.value - 2, pageCount.value - length + 1))
  return Array.from({ length }, (_, index) => start + index)
})

// 轮询或删除可能让末页消失。等请求结束后再回退，避免加载期间清空列表导致误跳。
let correctedTo = 0
watch([() => props.page, pageCount, () => props.disabled], ([page, count, disabled]) => {
  if (disabled) return
  if (page <= count) {
    correctedTo = 0
  } else if (correctedTo !== count) {
    correctedTo = count
    emit('change', count)
  }
}, { immediate: true })

function changeSize(event: Event) {
  size.value = Number((event.target as HTMLSelectElement).value)
  emit('change', 1)
}
</script>

<template>
  <nav class="pagination" :aria-label="label">
    <div class="pagination-layout">
      <span class="pagination-total" aria-live="polite">共 {{ total }} 条记录</span>
      <label class="pagination-size">每页
        <select :value="size" :disabled="disabled" :aria-label="`${label}每页条数`" @change="changeSize">
          <option v-for="value in PAGE_SIZES" :key="value" :value="value">{{ value }}</option>
        </select>
        <ChevronDown aria-hidden="true" />
      </label>
      <div class="pagination-pages">
        <button type="button" aria-label="首页" title="首页" :disabled="disabled || current <= 1" @click="emit('change', 1)"><ChevronsLeft aria-hidden="true" /></button>
        <button type="button" aria-label="上一页" title="上一页" :disabled="disabled || current <= 1" @click="emit('change', current - 1)"><ChevronLeft aria-hidden="true" /></button>
        <button
          v-for="value in numbers" :key="value" type="button" class="pagination-number"
          :class="{ distant: Math.abs(value - current) > 1 }"
          :aria-label="`第 ${value} 页`" :aria-current="value === current ? 'page' : undefined"
          :disabled="disabled" @click="value !== current && emit('change', value)"
        >{{ value }}</button>
        <button type="button" aria-label="下一页" title="下一页" :disabled="disabled || current >= pageCount" @click="emit('change', current + 1)"><ChevronRight aria-hidden="true" /></button>
        <button type="button" aria-label="末页" title="末页" :disabled="disabled || current >= pageCount" @click="emit('change', pageCount)"><ChevronsRight aria-hidden="true" /></button>
      </div>
    </div>
  </nav>
</template>

<style scoped>
.pagination {
  container: pagination / inline-size;
  flex: none;
  width: 100%;
  min-width: 0;
  border-top: 1px solid var(--line);
  background: var(--panel);
  color: #607568;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  line-height: 1.5;
}
.pagination-layout, .pagination-size, .pagination-pages { display: flex; align-items: center; }
.pagination-layout { padding: 8px 18px 6px 10px; gap: 8px 10px; flex-wrap: wrap; justify-content: flex-end; }
.pagination-total { margin-right: auto; }
.pagination-size { position: relative; gap: 8px; white-space: nowrap; }
.pagination-size select {
  appearance: none;
  width: 56px;
  height: 28px;
  padding: 0 18px 0 9px;
  border: 1px solid #dbe5dd;
  border-radius: var(--radius-sm);
  background: var(--panel);
  color: inherit;
  cursor: pointer;
}
.pagination-size svg { position: absolute; right: 3px; width: 14px; height: 14px; pointer-events: none; }
.pagination-pages { gap: 3px; max-width: 100%; flex-wrap: wrap; justify-content: center; }
.pagination-pages button {
  display: grid;
  place-items: center;
  min-width: 30px;
  height: 30px;
  padding: 0 4px;
  background: transparent;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.pagination-pages svg { width: 20px; height: 20px; }
.pagination-pages button:hover:enabled, .pagination-pages button[aria-current] { background: #e9f3ed; color: #126c49; }
.pagination-pages button[aria-current] { border-color: #b3d2bf; cursor: default; }
.pagination :disabled { cursor: not-allowed; color: #b9c5be; }
.pagination :focus-visible { outline: 2px solid var(--green); outline-offset: 1px; }
@container pagination (max-width: 530px) {
  .pagination-layout { padding: 8px 4px; }
  .pagination-pages { flex-basis: 100%; }
}
@container pagination (max-width: 305px) {
  .pagination-pages .distant { display: none; }
  .pagination-pages { gap: 0; }
}
@container pagination (max-width: 222px) {
  .pagination-pages .pagination-number:not([aria-current]) { display: none; }
}
@media (max-width: 640px), (pointer: coarse) {
  .pagination-pages button, .pagination-size select { min-width: var(--touch-target); min-height: var(--touch-target); }
  @container pagination (max-width: 440px) {
    .pagination-pages .distant { display: none; }
    .pagination-pages { gap: 0; }
  }
  @container pagination (max-width: 325px) {
    .pagination-pages .pagination-number:not([aria-current]) { display: none; }
  }
}
</style>
