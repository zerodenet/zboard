<template>
  <section class="plugin-detail plugin-schema-form">
    <header>
      <div>
        <h2>{{ schema.title || '插件参数配置' }}</h2>
        <p v-if="schema.description">{{ schema.description }}</p>
      </div>
      <span v-if="config" class="plugin-schema-meta">
        {{ config.configured ? '已有配置' : '尚未配置' }} · 修订 {{ config.revision }}
      </span>
    </header>
    <PageAlert v-if="error" tone="danger">
      {{ error }}
      <template #actions><UiButton variant="secondary" size="sm" @click="load">重试</UiButton></template>
    </PageAlert>
    <p v-if="loading && !config" role="status">正在读取配置版本…</p>
    <form v-else ref="formElement" class="plugin-schema-fields" novalidate @submit.prevent="save">
      <PageAlert v-if="formErrors.formError.value" tone="danger">{{ formErrors.formError.value }}</PageAlert>
      <PageAlert v-if="dirty || saving" tone="warning" title="插件配置不能暂存到第三方登录页">
        配置表单可能包含密钥，系统不会将其写入浏览器恢复草稿。请留在本页完成保存，或明确放弃修改后再离开。
      </PageAlert>
      <PageAlert tone="warning">
        保存将完整替换旧配置，请填写所有需要保留的参数；系统不会回显已有密钥。
      </PageAlert>
      <template v-for="field in fields" :key="field.key">
        <FormField
          v-if="field.prop.type === 'boolean'"
          :label="field.label"
          :name="`plugin-field-${field.key}`"
          :hint="field.prop.description"
          :error="formErrors.fields[field.key]"
          v-slot="{ controlAttrs }"
        >
          <label class="plugin-schema-checkbox">
            <UiCheckbox
              v-bind="controlAttrs"
              :model-value="Boolean(values[field.key])"
              :disabled="saving || loading"
              @update:model-value="setField(field.key, Boolean($event))"
            />
            <span>{{ field.prop.title || field.key }}</span>
          </label>
        </FormField>

        <FormField
          v-else-if="field.prop.enum && field.prop.enum.length"
          :label="field.label"
          :name="`plugin-field-${field.key}`"
          :required="field.required"
          :hint="field.prop.description"
          :error="formErrors.fields[field.key]"
          v-slot="{ controlAttrs }"
        >
          <UiSelect
            v-bind="controlAttrs"
            :model-value="values[field.key] === undefined ? '' : String(values[field.key])"
            :options="field.prop.enum.map(v => ({ value: String(v), label: String(v) }))"
            :placeholder="field.prop.placeholder || `选择${field.label}`"
            :disabled="saving || loading"
            @update:model-value="setEnumField(field.key, field.prop, String($event))"
          />
        </FormField>

        <FormField
          v-else-if="field.prop.type === 'number' || field.prop.type === 'integer'"
          :label="field.label"
          :name="`plugin-field-${field.key}`"
          :required="field.required"
          :hint="field.prop.description"
          :error="formErrors.fields[field.key]"
          v-slot="{ controlAttrs }"
        >
          <UiInput
            v-bind="controlAttrs"
            type="number"
            :step="field.prop.type === 'integer' ? '1' : 'any'"
            :min="field.prop.minimum"
            :max="field.prop.maximum"
            :placeholder="field.prop.placeholder"
            :model-value="values[field.key] === undefined ? '' : String(values[field.key])"
            :disabled="saving || loading"
            @update:model-value="setField(field.key, String($event))"
          />
        </FormField>

        <FormField
          v-else-if="field.prop.format === 'textarea' || field.prop.format === 'multiline'"
          :label="field.label"
          :name="`plugin-field-${field.key}`"
          :required="field.required"
          :hint="field.prop.description"
          :error="formErrors.fields[field.key]"
          v-slot="{ controlAttrs }"
        >
          <UiTextarea
            v-bind="controlAttrs"
            rows="4"
            :placeholder="field.prop.placeholder"
            :model-value="String(values[field.key] ?? '')"
            :disabled="saving || loading"
            @update:model-value="setField(field.key, String($event))"
          />
        </FormField>

        <FormField
          v-else
          :label="field.label"
          :name="`plugin-field-${field.key}`"
          :required="field.required"
          :hint="field.prop.description"
          :error="formErrors.fields[field.key]"
          v-slot="{ controlAttrs }"
        >
          <UiInput
            v-bind="controlAttrs"
            :type="field.secret ? 'password' : field.prop.format === 'url' ? 'url' : field.prop.format === 'email' ? 'email' : 'text'"
            :autocomplete="field.secret ? 'new-password' : 'off'"
            :placeholder="field.prop.placeholder"
            :model-value="String(values[field.key] ?? '')"
            :disabled="saving || loading"
            @update:model-value="setField(field.key, String($event))"
          />
        </FormField>
      </template>

      <div class="plugin-schema-actions">
        <UiButton type="submit" :loading="saving" :disabled="saving || loading || !config || !!error">
          保存配置
        </UiButton>
      </div>
    </form>
  </section>
</template>

<script setup lang="ts">
import { computed, onScopeDispose, reactive, ref, watch } from 'vue'
import { onBeforeRouteUpdate } from 'vue-router'
import FormField from '../components/FormField.vue'
import PageAlert from '../components/PageAlert.vue'
import UiButton from '../components/UiButton.vue'
import UiCheckbox from '../components/UiCheckbox.vue'
import UiInput from '../components/UiInput.vue'
import UiSelect from '../components/UiSelect.vue'
import UiTextarea from '../components/UiTextarea.vue'
import {
  fetchPluginConfig,
  savePluginConfig,
  type ConfigView,
  type PluginConfigSchema,
  type PluginConfigSchemaProperty,
} from '../api/plugins'
import { useRemoteResource } from '../composables/useRemoteResource'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { normalizeApiErrorMessage } from '../utils/apiError'

const props = defineProps<{
  pluginId: string
  schema: PluginConfigSchema
}>()
const emit = defineEmits<{ saved: [] }>()

const saving = ref(false)
const formElement = ref<HTMLElement | null>(null)
const formErrors = useFormErrors()
const values = reactive<Record<string, unknown>>({})

const requiredSet = computed(() => new Set(props.schema.required || []))
const fields = computed(() =>
  Object.entries(props.schema.properties || {}).map(([key, prop]) => ({
    key,
    prop,
    label: prop.title || key,
    required: requiredSet.value.has(key),
    secret: prop.format === 'password' || Boolean(prop['x-secret']),
  })),
)

function resetValues() {
  for (const key of Object.keys(values)) delete values[key]
  for (const field of fields.value) {
    if (field.prop.default !== undefined) {
      values[field.key] = field.prop.type === 'boolean' ? Boolean(field.prop.default) : field.prop.default
    } else if (field.prop.type === 'boolean') {
      values[field.key] = false
    } else {
      values[field.key] = ''
    }
  }
}

const { dirty, markClean, confirmDiscard } = useDirtyForm(() => JSON.stringify(values))
useReauthenticationDraft({
  scope: 'admin.plugin-config.blocker',
  permission: 'admin',
  ready: () => false,
  read: () => (dirty.value || saving.value ? { blocked: true } : null),
  sanitize: () => undefined,
  restore: () => false,
})
useUnsavedChangesGuard(() => saving.value || dirty.value, () => (saving.value ? false : confirmDiscard()))
onBeforeRouteUpdate(() => (saving.value ? false : confirmDiscard()))

let disposed = false
onScopeDispose(() => {
  disposed = true
  for (const key of Object.keys(values)) delete values[key]
})

const { data: config, loading, error, load, reset } = useRemoteResource<ConfigView | null>({
  initial: () => null,
  fetch: ({ signal }) => fetchPluginConfig(props.pluginId, signal),
  errorMessage: '无法读取配置版本，请重试。',
})

watch(
  () => [props.pluginId, props.schema],
  () => {
    reset()
    resetValues()
    formErrors.clear()
    markClean()
    void load()
  },
  { immediate: true },
)

function setField(key: string, value: unknown) {
  values[key] = value
  formErrors.clear(key)
}

function setEnumField(key: string, prop: PluginConfigSchemaProperty, raw: string) {
  if (prop.type === 'number' || prop.type === 'integer') {
    const parsed = Number(raw)
    setField(key, Number.isFinite(parsed) ? parsed : raw)
    return
  }
  setField(key, raw)
}

async function save() {
  if (saving.value || loading.value || !config.value || error.value) return
  const payload: Record<string, unknown> = {}
  const validationErrors: Record<string, string> = {}

  for (const field of fields.value) {
    const raw = values[field.key]
    if (field.prop.type === 'boolean') {
      payload[field.key] = Boolean(raw)
      continue
    }
    const text = raw === undefined || raw === null ? '' : String(raw).trim()
    if (!text) {
      if (field.required) validationErrors[field.key] = `请填写${field.label}。`
      continue
    }
    if (field.prop.type === 'number' || field.prop.type === 'integer') {
      const parsed = Number(text)
      if (!Number.isFinite(parsed) || (field.prop.type === 'integer' && !Number.isInteger(parsed))) {
        validationErrors[field.key] = `请输入有效的${field.prop.type === 'integer' ? '整数' : '数字'}。`
        continue
      }
      if (field.prop.minimum !== undefined && parsed < field.prop.minimum) {
        validationErrors[field.key] = `不能小于 ${field.prop.minimum}。`
        continue
      }
      if (field.prop.maximum !== undefined && parsed > field.prop.maximum) {
        validationErrors[field.key] = `不能大于 ${field.prop.maximum}。`
        continue
      }
      payload[field.key] = parsed
    } else {
      payload[field.key] = String(raw)
    }
  }

  if (!(await formErrors.applyValidation(validationErrors, formElement))) return
  saving.value = true
  try {
    const updated = await savePluginConfig(props.pluginId, config.value.revision, payload)
    if (!disposed) {
      config.value = updated
      for (const field of fields.value) {
        if (field.secret) values[field.key] = ''
      }
      markClean()
      emit('saved')
    }
  } catch (cause) {
    if (!disposed) {
      await formErrors.applyApiError(
        cause,
        normalizeApiErrorMessage(cause, '保存失败，请检查配置参数后重试。', 'plugin-management'),
        formElement,
      )
    }
  } finally {
    saving.value = false
  }
}
</script>
