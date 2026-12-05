<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { useRouter } from 'vue-router'

import { t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { useAsyncAction } from '../../shared/useAsyncAction'
import UiConfirmDialog from '../../shared/ui/UiConfirmDialog.vue'
import UiSideDrawer from '../../shared/ui/UiSideDrawer.vue'
import UiDropdown from '../../shared/ui/UiDropdown.vue'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiInput from '../../shared/ui/UiInput.vue'
import UiMoreMenu from '../../shared/ui/UiMoreMenu.vue'
import { UiBox, UiButton, UiForm, UiInline } from '../../shared/ui/elements'
import type { IconName } from '../../shared/ui/icons'
import { allProjects, defaultProject, projectScopeKey, projectTargetId } from './projectScope'
import type { ProjectScope } from './projectScope'
import type { Project } from './sessionModels'
import { useSessionStore } from './sessionStore'

type ProjectChoice = { scope: ProjectScope; name: string; icon: IconName; project: Project | undefined }

const props = defineProps<{ hideAll?: boolean; compact?: boolean }>()
const store = useSessionStore()
const router = useRouter()
const inputId = useId()
const dialogOpen = ref(false)
const action = ref<'add' | 'rename' | 'remove'>('add')
const target = ref<Project>()
const name = ref('')
const { busy: saving, perform } = useAsyncAction('projects.updateFailed')

const choices = computed(() => {
  const items: ProjectChoice[] = [
    { scope: allProjects, name: t('projects.all'), icon: 'folder-open-line', project: undefined },
    { scope: defaultProject, name: t('projects.default'), icon: 'folder-3-line', project: undefined },
    ...store.projects.map<ProjectChoice>((project) => ({
      scope: { kind: 'project', id: project.id }, name: project.name, icon: 'folder-3-line', project,
    })),
  ]
  return items.filter((item) => !props.hideAll || item.scope.kind !== 'all')
    .map((item) => ({ ...item, key: projectScopeKey(item.scope) }))
})
const selected = computed(() => props.hideAll ? store.draftProject : store.selectedProject)
const selectedKey = computed(() => projectScopeKey(selected.value))
const label = computed(() => choices.value.find((item) => item.key === selectedKey.value)?.name ??
  t(props.hideAll ? 'projects.default' : 'projects.all'))
const dialogTitle = computed(() => t(
  action.value === 'add' ? 'projects.add' : action.value === 'rename' ? 'projects.rename' : 'projects.remove',
))

function openDialog(next: typeof action.value, project?: Project) {
  action.value = next
  target.value = project
  name.value = project?.name ?? ''
  dialogOpen.value = true
}

function manageSandbox(project: ProjectScope) {
  if (project.kind !== 'all') {
    void router.push({ name: 'project-sandbox', params: { projectId: projectTargetId(project) ?? '' } })
  }
}

function choose(scope: ProjectScope, close: (restoreFocus?: boolean) => void) {
  if (props.hideAll) {
    if (scope.kind !== 'all') store.selectDraftProject(scope)
  } else {
    store.selectProject(scope)
  }
  close(true)
}

function save() {
  const item = target.value
  const operation = action.value
  return perform(async (signal) => {
    let saved = false
    if (operation === 'add') saved = await store.createProject(name.value, signal, !props.hideAll)
    else if (item && operation === 'rename') saved = await store.renameProject(item.id, name.value, signal)
    else if (item) saved = await store.removeProject(item.id, signal)
    if (!saved) return
    dialogOpen.value = false
    notify.success(t(operation === 'add' ? 'projects.added' : operation === 'rename' ? 'projects.renamed' : 'projects.removed'))
  }, operation === 'add' ? 'projects.addFailed' : 'projects.updateFailed')
}

function chooseProjectAction(
  next: 'rename' | 'remove',
  project: Project | undefined,
  close: (restoreFocus?: boolean) => void,
  closeActions: () => void,
) {
  closeActions()
  close(true)
  openDialog(next, project)
}

function openSandbox(project: ProjectScope, close: () => void, closeActions: () => void) {
  closeActions()
  close()
  manageSandbox(project)
}

function addProject(close: (restoreFocus?: boolean) => void) {
  close(true)
  openDialog('add')
}
</script>

<template>
  <UiDropdown
    class="project-dropdown"
    :class="{ 'project-dropdown--compact': compact }"
    :label="t('common.choiceSummary', { label: t('workspace.project'), value: label })"
    scroll
    floating
  >
    <template #trigger>
      <UiBox class="project-trigger">
        <UiIcon :name="selected.kind === 'all' ? 'folder-open-line' : 'folder-3-line'" />
        <UiInline class="project-name">{{ label }}</UiInline>
        <UiIcon name="arrow-down-s-line" />
      </UiBox>
    </template>
    <template #default="{ close }">
      <UiBox class="project-options">
        <UiBox v-for="item in choices" :key="item.key" class="project-option">
          <UiButton
            class="menu-item"
            :aria-current="item.key === selectedKey ? 'true' : undefined"
            :title="item.name"
            @click="choose(item.scope, close)"
          >
            <UiIcon :name="item.icon" /> <UiInline class="project-option-name">{{ item.name }}</UiInline>
            <UiIcon v-show="item.key === selectedKey" class="menu-tail" name="check-line" />
          </UiButton>
          <UiMoreMenu
            v-show="item.scope.kind !== 'all'"
            :label="t('projects.actionsFor', { name: item.name })"
            boundary=".project-options"
            :disabled="saving"
          >
            <template #default="{ close: closeActions }">
              <UiButton
                class="menu-item"
                @click="openSandbox(item.scope, close, closeActions)"
              >
                <UiIcon name="terminal-box-line" /> {{ t('sandbox.manage') }}
              </UiButton>
              <UiButton
                v-show="item.project"
                class="menu-item"
                @click="chooseProjectAction('rename', item.project, close, closeActions)"
              >
                <UiIcon name="edit-line" /> {{ t('projects.rename') }}
              </UiButton>
              <UiButton
                v-show="item.project"
                class="menu-item danger"
                @click="chooseProjectAction('remove', item.project, close, closeActions)"
              >
                <UiIcon name="delete-bin-line" /> {{ t('projects.remove') }}
              </UiButton>
            </template>
          </UiMoreMenu>
        </UiBox>
      </UiBox>
      <UiButton class="menu-item" @click="addProject(close)">
        <UiIcon name="add-line" /> {{ t('projects.add') }}
      </UiButton>
    </template>
  </UiDropdown>

  <UiSideDrawer
    v-if="action !== 'remove'"
    v-model="dialogOpen"
    :title="dialogTitle"
    :busy="saving"
  >
    <UiForm :id="inputId + '-form'" @submit.prevent="save">
      <UiInput
        :id="inputId"
        v-model="name"
        :label="t('projects.name')"
        autofocus
      />
    </UiForm>
    <template #footer>
      <UiBox class="drawer-footer-actions">
        <UiButton class="outline-button" :disabled="saving" @click="dialogOpen = false">{{ t('common.cancel') }}</UiButton>
        <UiButton type="submit" :form="inputId + '-form'" :disabled="saving">
          {{ action === 'rename' ? t('projects.saveName') : dialogTitle }}
        </UiButton>
      </UiBox>
    </template>
  </UiSideDrawer>
  <UiConfirmDialog
    v-else
    v-model="dialogOpen"
    :title="dialogTitle"
    :message="t('projects.confirmRemove', { name: target?.name ?? '' })"
    :busy="saving"
    dismiss-while-busy
    spacing="form"
    @confirm="save"
  />
</template>

<style lang="less" scoped>
.project-dropdown { flex-shrink: 0; }
.project-dropdown :deep(.dropdown-trigger) { border-radius: var(--radius-card); }
.project-dropdown :deep(.dropdown-content) { text-align: start; }

.project-trigger {
  display: flex;
  height: 32px;
  max-width: 17rem;
  align-items: center;
  gap: 4px;
  padding-inline: 8px;
  border-radius: var(--radius-card);
  color: var(--muted);
  background: var(--surface-2);
  font-size: 0.875rem;
}

.project-dropdown--compact .project-trigger { max-width: 7.5rem; }

.project-trigger:hover {
  color: var(--foreground);
  background: var(--sidebar-bg);
}

.project-dropdown[open] .project-trigger {
  color: var(--foreground);
  background: var(--selection-bg);
}

.project-name {
  min-width: 0;
  overflow: hidden;
  font-size: 0.8rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.project-option { display: flex; align-items: center; }
.project-option > .menu-item { flex: 1 1 auto; min-width: 0; }
.project-option > .more-menu { flex: 0 0 auto; }
.project-option > .more-menu :deep(.more-menu-trigger) { background: transparent; }
.project-option-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
