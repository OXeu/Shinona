<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'

import { t } from '../../shared/i18n'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSearchField from '../../shared/ui/UiSearchField.vue'
import { UiBox, UiButton, UiHeader, UiInline, UiList, UiListItem, UiNav, UiSection, UiSubheading } from '../../shared/ui/elements'
import type { IconName } from '../../shared/ui/icons'
import type { WorkspaceEntry, WorkspaceList } from './workspaceApi'

const props = defineProps<{
  files: WorkspaceList<WorkspaceEntry> | null
  folder: string
  root: string
  busy: boolean
  refreshing?: boolean
}>()
const emit = defineEmits<{ browse: [path: string]; preview: [path: string]; setRoot: []; refresh: [] }>()
const searching = ref(false)
const query = ref('')
const selectedPath = ref('')
const searchInput = useTemplateRef('searchInput')
const searchToggle = useTemplateRef('searchToggle')
const breadcrumbNav = shallowRef<HTMLElement | null>(null)

const entries = computed(() => props.files?.entries ?? [])
const folderCount = computed(() => entries.value.filter(entry => entry.directory).length)
const fileCount = computed(() => entries.value.length - folderCount.value)
const visibleEntries = computed(() => {
  const term = query.value.trim().toLowerCase()
  return term ? entries.value.filter(entry => entry.name.toLowerCase().includes(term)) : entries.value
})
const breadcrumbs = computed(() => {
  const segments = [{ name: t('workspace.name'), path: '.' }]
  if (props.folder === '.') return segments

  let path = ''
  for (const name of props.folder.split('/')) {
    path = path ? `${path}/${name}` : name
    segments.push({ name, path })
  }
  return segments
})
const parentFolder = computed(() => breadcrumbs.value.at(-2)?.path ?? '.')

watch(() => props.folder, () => {
  query.value = ''
  selectedPath.value = ''
})

watch([() => props.folder, () => Boolean(props.files), breadcrumbNav], ([, , nav]) => {
  if (nav) nav.scrollLeft = nav.scrollWidth
}, { flush: 'post' })

function setBreadcrumbNav(element: HTMLElement | null) {
  breadcrumbNav.value = element
}

async function openSearch() {
  searching.value = true
  await nextTick()
  searchInput.value?.focus()
}

async function closeSearch() {
  searching.value = false
  query.value = ''
  await nextTick()
  searchToggle.value?.$el.focus({ preventScroll: true })
}

function fileIcon(name: string): IconName {
  if (/\.(ts|js|vue|go|py|rs|c|cpp|java|sh|css|less|html|sql)$/i.test(name)) return 'file-code-line'
  if (/\.(json|yaml|yml|toml|xml)$/i.test(name)) return 'braces-line'
  if (/\.md$/i.test(name)) return 'markdown-line'
  if (/\.(png|jpe?g|webp|svg|gif)$/i.test(name)) return 'image-line'
  return 'file-text-line'
}

function openEntry(entry: WorkspaceEntry) {
  if (entry.directory) {
    emit('browse', entry.path)
    return
  }
  selectedPath.value = entry.path
  emit('preview', entry.path)
}
</script>

<template>
  <UiSection class="workspace-view" :aria-label="t('repository.files')">
    <UiBox class="workspace-card">
      <UiHeader class="workspace-card-header">
        <UiSearchField
          v-if="searching"
          ref="searchInput"
          v-model="query"
          compact
          :label="t('repository.searchFiles')"
          class="files-header-search"
          @keydown.esc.stop.prevent="closeSearch"
        />
        <UiSubheading v-if="!searching" class="workspace-card-title">{{ t('repository.files') }}</UiSubheading>
        <UiInline v-if="!searching && files" class="workspace-card-subtitle">
          {{ t('repository.fileSummary', { files: fileCount, folders: folderCount }) }}
        </UiInline>
        <UiBox class="workspace-card-end">
          <UiIconButton
            v-if="searching"
            class="workspace-card-icon-btn"
            icon="close-line"
            :label="t('repository.clearSearch')"
            @click="closeSearch"
          />
          <UiIconButton
            v-else
            ref="searchToggle"
            class="workspace-card-icon-btn"
            icon="search-line"
            :label="t('repository.searchFiles')"
            @click="openSearch"
          />
          <UiIconButton
            class="workspace-card-icon-btn"
            icon="refresh-line"
            :label="t('repository.refresh')"
            :disabled="refreshing || busy"
            @click="emit('refresh')"
          />
        </UiBox>
      </UiHeader>
      <UiBox class="files-path-bar">
        <UiIconButton
          class="workspace-card-icon-btn"
          icon="arrow-up-line"
          :label="t('repository.parentFolder')"
          :disabled="folder === '.'"
          @click="emit('browse', parentFolder)"
        />
        <UiNav class="files-breadcrumbs" :aria-label="t('repository.files')" :element-ref="setBreadcrumbNav">
          <UiInline v-for="(segment, index) in breadcrumbs" :key="segment.path" class="files-breadcrumb">
            <UiInline v-if="index" aria-hidden="true">/</UiInline>
            <UiInline v-if="segment.path === folder" class="files-current-folder" aria-current="location">
              {{ segment.name }}
            </UiInline>
            <UiButton v-else class="files-folder-link" @click="emit('browse', segment.path)">{{ segment.name }}</UiButton>
          </UiInline>
        </UiNav>
        <UiButton
          v-if="folder !== (root || '.')"
          class="files-root-action secondary-button"
          :disabled="busy"
          :title="t('repository.setRootHint')"
          @click="emit('setRoot')"
        >
          {{ t('repository.setRoot') }}
        </UiButton>
        <UiInline v-else-if="root && root !== '.'" class="files-root-badge" :title="t('repository.setRootHint')">
          <UiIcon name="git-repository-line" />
          {{ t('repository.currentRoot') }}
        </UiInline>
      </UiBox>
      <UiBox class="workspace-scroll files-scroll">
        <UiInline v-if="files?.truncated" class="workspace-note">{{ t('repository.truncated') }}</UiInline>
        <UiBox v-if="files && !visibleEntries.length" class="workspace-empty-state">
          <UiIcon name="folder-open-line" />
          <UiInline>{{ t(query.trim() ? 'repository.noMatchingFiles' : 'repository.noFiles') }}</UiInline>
        </UiBox>
        <UiList v-else-if="visibleEntries.length" class="workspace-rows">
          <UiListItem v-for="entry in visibleEntries" :key="entry.path">
            <UiButton
              class="workspace-row files-row"
              :class="{ 'files-row--directory': entry.directory }"
              :title="entry.name"
              :aria-pressed="entry.directory ? undefined : selectedPath === entry.path"
              @click="openEntry(entry)"
            >
              <UiIcon class="files-entry-icon" :name="entry.directory ? 'folder-3-line' : fileIcon(entry.name)" />
              <UiInline class="workspace-ellipsis">{{ entry.name }}</UiInline>
              <UiIcon v-if="entry.directory" class="files-chevron" name="arrow-right-s-line" />
            </UiButton>
          </UiListItem>
        </UiList>
      </UiBox>
    </UiBox>
  </UiSection>
</template>

<style lang="less" scoped>
.files-header-search { flex: 1 1 0; }

.files-path-bar {
  display: flex;
  flex: none;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 4px 8px;
  border-bottom: 1px solid var(--border);
  background: var(--sidebar-bg);
}

.files-breadcrumbs {
  display: flex;
  flex: 1 1 0;
  align-items: center;
  gap: 4px;
  min-width: 0;
  overflow: auto hidden;
  padding: 2px;
  color: var(--muted);
  font-size: 0.75rem;
  white-space: nowrap;
  scroll-behavior: smooth;
  scrollbar-width: thin;
}

.files-breadcrumb {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 4px;
}

.files-folder-link {
  padding: 2px 3px;
  color: var(--muted);
  background: transparent;
  font-weight: 500;
}

.files-folder-link:hover {
  color: var(--foreground);
  background: var(--selection-bg);
}

.files-current-folder {
  color: var(--foreground);
  font-weight: 550;
}

.files-root-action,
.files-root-badge {
  flex: none;
  padding: 3px 6px;
  font-size: 0.72rem;
  white-space: nowrap;
}

.files-root-action { border: 1px solid var(--border-hover); }

.files-root-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border-radius: var(--radius-full);
  color: var(--muted);
  background: var(--selection-bg);
}

.files-scroll {
  display: flex;
  flex-direction: column;
}

.files-row:not(.files-row--directory) { font-family: ui-monospace, monospace; }
.files-row--directory { font-weight: 550; }
.files-row--directory .files-entry-icon { color: var(--folder); }

.files-entry-icon,
.files-chevron { color: var(--muted-icon); }

.files-chevron { transition: color var(--duration-fast), translate var(--duration-fast); }

.files-row:hover .files-chevron {
  color: var(--foreground);
  translate: 2px;
}

@media (prefers-reduced-motion: reduce) {
  .files-breadcrumbs { scroll-behavior: auto; }
  .files-chevron { transition: none; }
}
</style>
