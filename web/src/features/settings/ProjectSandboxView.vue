<script setup lang="ts">
import { computed, useId, useTemplateRef } from 'vue'
import { RouterLink } from 'vue-router'

import { t } from '../../shared/i18n'
import UiChoiceDropdown from '../../shared/ui/UiChoiceDropdown.vue'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiTooltip from '../../shared/ui/UiTooltip.vue'
import { UiBox, UiButton, UiForm, UiHeading, UiInline, UiSection, UiSubheading } from '../../shared/ui/elements'
import { projectScopeKey, projectTargetId } from '../sessions/projectScope'
import type { ProjectTarget } from '../sessions/projectScope'
import ProjectSnapshotsSection from './ProjectSnapshotsSection.vue'
import { useProjectSandbox } from './useProjectSandbox'

const props = defineProps<{ project: ProjectTarget }>()
const templateId = useId()
const timeoutId = useId()
const {
  statusKeys, snapshot, loading, busy, confirmOpen, action, provider, template, timeout, onTimeout, providerOptions,
  defaults, configured, timeoutOptions, validTimeout, dirty, recreateLabel, timeoutActionNotice, confirmTitle, confirmMessage,
  refresh, chooseProvider, prepare, perform, providerName,
} = useProjectSandbox(() => props.project)
const snapshotsSection = useTemplateRef<{ busy: boolean }>('snapshotsSection')
const sandboxBusy = computed(() => busy.value || snapshotsSection.value?.busy === true)
const canSaveSnapshot = computed(() => !!snapshot.value?.sandboxId &&
  (snapshot.value.state === 'RUNNING' || snapshot.value.state === 'PAUSED'))
</script>

<template>
  <UiBox class="page sandbox-page">
    <RouterLink class="ghost-button back-link" :to="{ name: 'sessions' }">
      <UiIcon name="arrow-left-line" /> {{ t('sessions.heading') }}
    </RouterLink>
    <UiHeading>{{ t('sandbox.manage') }}</UiHeading>
    <UiBox v-show="snapshot" class="project-name">{{ snapshot?.project.name || t('projects.default') }}</UiBox>

    <UiSection class="sandbox-section" :aria-label="t('sandbox.status')">
      <UiBox class="status-header">
        <UiSubheading>{{ t('sandbox.status') }}</UiSubheading>
        <UiButton class="secondary-button" :disabled="sandboxBusy || loading" @click="refresh()">
          {{ t(loading ? 'sandbox.refreshing' : 'sandbox.refresh') }}
        </UiButton>
      </UiBox>
      <UiBox v-show="snapshot" class="status-body">
        <UiInline class="state" :data-state="snapshot?.state">{{ snapshot ? t(statusKeys[snapshot.state]) : '' }}</UiInline>
        <UiInline>{{ providerName(snapshot?.effective.provider ?? '', snapshot?.providerLabel) }}</UiInline>
        <UiInline v-show="snapshot?.sandboxId" class="sandbox-id">{{ snapshot?.sandboxId }}</UiInline>
      </UiBox>
      <UiBox v-if="timeoutActionNotice" class="sandbox-hint">{{ timeoutActionNotice }}</UiBox>
      <UiBox v-show="configured" class="sandbox-actions">
        <UiButton
          class="secondary-button"
          :disabled="sandboxBusy || loading || (snapshot?.state !== 'NONE' && !snapshot?.sandboxId)"
          @click="prepare(snapshot?.state === 'NONE' ? 'create' : 'recreate')"
        >
          {{ recreateLabel }}
        </UiButton>
        <UiButton
          class="secondary-button danger"
          :disabled="sandboxBusy || loading || !snapshot?.sandboxId"
          @click="prepare('destroy')"
        >
          {{ t('sandbox.destroy') }}
        </UiButton>
      </UiBox>
    </UiSection>

    <UiSection v-show="snapshot" class="sandbox-section form-fields" :aria-label="t('sandbox.configuration')">
      <UiSubheading>{{ t('sandbox.configuration') }}</UiSubheading>
      <UiBox v-show="!providerOptions.length" class="sandbox-hint">
        <RouterLink :to="{ name: 'settings', query: { section: 'ssh' } }">{{ t('ssh.add') }}</RouterLink>
      </UiBox>
      <UiForm v-show="providerOptions.length" @submit.prevent="!sandboxBusy && validTimeout && dirty && defaults && prepare('save')">
        <UiChoiceDropdown
          :model-value="provider"
          :label="t('sandbox.provider')"
          :placeholder="providerName(provider, snapshot?.providerLabel)"
          :options="providerOptions"
          :disabled="sandboxBusy || loading"
          @update:model-value="chooseProvider"
        />
        <UiInput
          :id="templateId"
          v-model="template"
          :label="t(provider === 'e2b' ? 'sandbox.template' : 'sandbox.image')"
          :placeholder="defaults ? t('sandbox.inheritValue', { value: defaults.template }) : undefined"
          :disabled="sandboxBusy || loading || !defaults"
          maxlength="255"
        />
        <UiBox v-show="provider === 'e2b'" class="form-fields">
          <UiInput
            :id="timeoutId"
            v-model="timeout"
            :label="t('sandbox.timeout')"
            :placeholder="defaults ? t('sandbox.inheritValue', { value: defaults.timeoutSeconds }) : undefined"
            :disabled="sandboxBusy || loading || !defaults"
            :aria-invalid="!validTimeout"
            inputmode="numeric"
            maxlength="5"
          >
            <template #help>
              <UiTooltip
                :label="t('common.helpFor', { label: t('sandbox.timeout') })"
                :text="t('sandbox.timeoutOnConnect')"
              />
            </template>
          </UiInput>
          <UiChoiceDropdown
            v-model="onTimeout"
            :label="t('sandbox.onTimeout')"
            :options="timeoutOptions"
            :disabled="sandboxBusy || loading || !defaults"
          />
          <UiBox v-show="!validTimeout" class="sandbox-hint">{{ t('sandbox.invalidTimeout') }}</UiBox>
        </UiBox>
        <UiBox class="form-actions">
          <UiButton type="submit" :disabled="sandboxBusy || loading || !dirty || !defaults || !validTimeout">
            {{ t(busy && action === 'save' ? 'settings.saving' : 'settings.save') }}
          </UiButton>
        </UiBox>
      </UiForm>
    </UiSection>
    <ProjectSnapshotsSection
      :key="projectScopeKey(project)"
      ref="snapshotsSection"
      class="sandbox-section"
      :project-id="projectTargetId(project)"
      :can-save="canSaveSnapshot"
      :disabled="busy || loading || confirmOpen"
      :dirty="dirty"
      :providers="providerOptions"
      @applied="refresh(true)"
    />
  </UiBox>

  <UiConfirmDialog
    v-model="confirmOpen"
    :title="confirmTitle"
    :message="confirmMessage"
    :busy="busy"
    spacing="form"
    @confirm="perform"
  />
</template>

<style lang="less" scoped>
.back-link { display: inline-flex; gap: 5px; align-items: center; margin: 0 0 12px -8px; padding: 4px 8px; }
.project-name { margin-top: 4px; color: var(--muted); }
.sandbox-section { margin-top: 20px; padding: 16px; border: 1px solid var(--border); border-radius: var(--radius-lg); }
.status-header, .status-body, .sandbox-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.status-header { justify-content: space-between; }
.status-body, .sandbox-actions { margin-top: 10px; }
.sandbox-hint, .status-body { color: var(--muted); }
.state { padding: 3px 8px; border-radius: var(--radius-full); background: var(--selection-bg); color: var(--foreground); }
.sandbox-id { font-family: monospace; overflow-wrap: anywhere; }
.sandbox-actions button { border: 1px solid var(--border); }
.sandbox-actions .danger { color: var(--danger); }
</style>
