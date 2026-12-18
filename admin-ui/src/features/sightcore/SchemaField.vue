<script setup lang="ts">
import { computed } from 'vue'
import { initial, labels, resolve, type Json, type Schema } from './schema'
defineOptions({ name: 'SchemaField' })
const props = defineProps<{ schema: Schema; root: Schema; modelValue: Json; name?: string; choices?: Record<string, { value: string; label: string }[]> }>()
const emit = defineEmits<{ 'update:modelValue': [value: Json] }>()
const spec = computed(() => resolve(props.schema, props.root))
const nullable = computed(() => props.schema.anyOf?.some(x => x.type === 'null'))
const entries = computed(() => Object.entries(spec.value.properties || {}))
const array = computed(() => Array.isArray(props.modelValue) ? props.modelValue : [])
const object = computed<Record<string, Json>>(() => props.modelValue && typeof props.modelValue === 'object' && !Array.isArray(props.modelValue) ? props.modelValue : {})
const options = computed(() => props.choices?.[props.name || ''])
function child(key: string, value: Json) { emit('update:modelValue', { ...object.value, [key]: value }) }
function item(index: number, value: Json) { const next = [...array.value]; next[index] = value; emit('update:modelValue', next) }
function toggleNull(event: Event) { emit('update:modelValue', (event.target as HTMLInputElement).checked ? initial(spec.value, props.root) : null) }
function number(event: Event) { const value = (event.target as HTMLInputElement).valueAsNumber; if (Number.isFinite(value)) emit('update:modelValue', value) }
function select(event: Event) { const value = (event.target as HTMLSelectElement).value; emit('update:modelValue', spec.value.enum?.find(item => String(item) === value) ?? value) }
</script>

<template>
  <div class="sc-field">
    <label v-if="nullable" class="sc-null"><input type="checkbox" :checked="modelValue !== null" @change="toggleNull">启用限定值（取消为不限定）</label>
    <template v-if="modelValue !== null || !nullable">
      <div v-if="spec.type === 'object'" class="sc-fields">
        <div v-for="[key, field] in entries" :key="key" class="sc-property">
          <label class="sc-label">{{ labels[key] || field.title || key }}<span v-if="spec.required?.includes(key)" aria-label="必填"> *</span><small>{{ key }}</small></label>
          <SchemaField :name="key" :schema="field" :root="root" :model-value="object[key] === undefined ? initial(field, root) : object[key]!" :choices="choices" @update:model-value="child(key, $event)" />
        </div>
      </div>
      <div v-else-if="spec.type === 'array'" class="sc-array">
        <div v-for="(value, index) in array" :key="index" class="sc-array-item">
          <span class="sc-index">{{ index + 1 }}</span>
          <SchemaField :name="name" :schema="spec.items || {}" :root="root" :model-value="value" :choices="choices" @update:model-value="item(index, $event)" />
          <button type="button" class="btn" :disabled="array.length <= (spec.minItems || 0)" :aria-label="`删除第 ${index + 1} 项`" @click="emit('update:modelValue', array.filter((_, n) => n !== index))">删除</button>
        </div>
        <button type="button" class="btn" :disabled="array.length >= (spec.maxItems ?? 1000)" @click="emit('update:modelValue', [...array, initial(spec.items || {}, root)])">添加{{ labels[name || ''] || '条目' }}</button>
      </div>
      <input v-else-if="spec.type === 'boolean'" type="checkbox" :checked="Boolean(modelValue)" :aria-label="labels[name || ''] || name" @change="emit('update:modelValue', ($event.target as HTMLInputElement).checked)">
      <select v-else-if="spec.enum || options" class="sc-control" :value="String(modelValue ?? '')" :aria-label="labels[name || ''] || name" @change="select">
        <option v-if="options" value="">请选择</option><option v-for="choice in options || (spec.enum || []).map(v => ({ value: String(v), label: String(v) }))" :key="choice.value" :value="choice.value">{{ choice.label }}</option>
      </select>
      <input v-else-if="spec.type === 'number' || spec.type === 'integer'" class="sc-control" type="number" :aria-label="labels[name || ''] || name" :value="Number(modelValue)" :min="spec.minimum ?? spec.exclusiveMinimum" :max="spec.maximum" :step="spec.multipleOf ?? (spec.type === 'integer' ? 1 : 'any')" @input="number">
      <input v-else class="sc-control" :aria-label="labels[name || ''] || name" :value="String(modelValue ?? spec.const ?? '')" :readonly="spec.const !== undefined" :minlength="spec.minLength" :maxlength="spec.maxLength" :pattern="spec.pattern" @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)">
      <small v-if="spec.description" class="sc-hint">{{ spec.description }}</small>
    </template>
  </div>
</template>

<style scoped>
.sc-fields{display:grid;gap:14px}.sc-property{min-width:0}.sc-label{display:block;font-weight:600;margin-bottom:5px}.sc-label small{font-weight:400;color:var(--muted);margin-left:8px}.sc-control{width:100%;min-height:32px;border:1px solid var(--line);border-radius:4px;padding:6px 8px;background:var(--panel,#fff)}.sc-control[readonly]{background:var(--bg,#f5f7fa);color:var(--muted)}.sc-fields .sc-fields{border-left:2px solid var(--line);padding-left:14px}.sc-array{display:grid;gap:10px}.sc-array-item{display:flex;align-items:flex-start;gap:10px;border:1px solid var(--line);padding:10px;border-radius:6px}.sc-array-item>.sc-field{flex:1;min-width:0}.sc-index{color:var(--muted);padding-top:6px}.sc-hint{display:block;color:var(--muted);margin-top:4px}.sc-null{display:flex;gap:6px;margin-bottom:8px}
</style>
