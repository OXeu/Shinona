<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { copyText } from '../../shared/clipboard'
import { languageTag, t } from '../../shared/i18n'
import { notify } from '../../shared/notifications'
import { formatTime } from '../../shared/time'
import UiIcon from '../../shared/ui/UiIcon.vue'
import UiIconButton from '../../shared/ui/UiIconButton.vue'
import UiSearchField from '../../shared/ui/UiSearchField.vue'
import UiSplitPanel from '../../shared/ui/UiSplitPanel.vue'
import { UiBox, UiButton, UiHeader, UiInline, UiList, UiListItem, UiSection, UiSubheading, UiTime } from '../../shared/ui/elements'
import type { GitCommit, WorkspaceList } from './workspaceApi'

const props = defineProps<{ history: WorkspaceList<GitCommit> | null; refreshing?: boolean }>()
const emit = defineEmits<{ preview: [commit: GitCommit]; refresh: [] }>()
const listSize = ref(58)
const filter = ref('')
const selectedHash = ref('')
const copied = ref(false)

const visibleCommits = computed(() => {
  const language = languageTag()
  const query = filter.value.trim().toLocaleLowerCase(language)
  return (props.history?.entries ?? []).filter(({ subject, author, hash }) =>
    [subject, author, hash].some((value) => value.toLocaleLowerCase(language).includes(query)))
})
const selectedCommit = computed(() => visibleCommits.value.find(({ hash }) => hash === selectedHash.value))

watch(visibleCommits, (commits) => {
  if (!commits.some(({ hash }) => hash === selectedHash.value)) {
    selectedHash.value = commits[0]?.hash ?? ''
  }
}, { immediate: true })

watch(selectedCommit, () => {
  copied.value = false
})

async function copyHash(hash: string) {
  try {
    await copyText(hash)
    if (selectedCommit.value?.hash === hash) copied.value = true
    notify.success(t('repository.hashCopied'))
  } catch {
    notify.error(t('repository.copyHashFailed'))
  }
}
</script>

<template>
  <UiSection class="workspace-view" :aria-label="t('repository.history')">
    <UiSplitPanel
      v-model="listSize"
      class="history-split workspace-split"
      direction="column"
      :start-min="120"
      :end-min="140"
      :label="t('repository.resizeHistory')"
    >
      <template #start>
        <UiSection class="workspace-card" :aria-label="t('repository.commitHistory')">
          <UiHeader class="workspace-card-header">
            <UiSubheading class="workspace-card-title">{{ t('repository.commitHistory') }}</UiSubheading>
            <UiInline v-if="visibleCommits.length" class="workspace-card-subtitle">{{ visibleCommits.length }}</UiInline>
            <UiBox class="workspace-card-end">
              <UiIconButton
                class="workspace-card-icon-btn"
                icon="refresh-line"
                :label="t('repository.refresh')"
                :disabled="refreshing"
                @click="emit('refresh')"
              />
            </UiBox>
          </UiHeader>
          <UiBox class="history-toolbar">
            <UiSearchField v-model="filter" compact :label="t('repository.searchHistory')" />
          </UiBox>
          <UiBox class="workspace-scroll history-list-body">
            <UiInline v-if="history?.truncated" class="workspace-note">{{ t('repository.truncated') }}</UiInline>
            <UiBox v-if="history && !visibleCommits.length" class="workspace-empty-state">
              <UiIcon name="git-commit-line" />
              <UiInline>{{ t(filter.trim() ? 'repository.noMatches' : 'repository.noCommits') }}</UiInline>
            </UiBox>
            <UiList v-else-if="visibleCommits.length" class="workspace-rows">
              <UiListItem v-for="commit in visibleCommits" :key="commit.hash">
                <UiButton
                  class="workspace-row history-item"
                  :title="commit.subject"
                  :aria-pressed="selectedCommit?.hash === commit.hash"
                  @click="selectedHash = commit.hash"
                  @dblclick="emit('preview', commit)"
                >
                  <UiInline class="workspace-ellipsis history-item-subject">{{ commit.subject }}</UiInline>
                  <UiInline class="workspace-meta history-item-meta">
                    <UiInline class="history-hash-badge">{{ commit.short }}</UiInline>
                    <UiInline class="workspace-ellipsis">{{ commit.author }}</UiInline>
                    <UiTime class="workspace-ellipsis" :datetime="commit.date">{{ formatTime(commit.date) }}</UiTime>
                  </UiInline>
                </UiButton>
              </UiListItem>
            </UiList>
          </UiBox>
        </UiSection>
      </template>
      <template #end>
        <UiSection class="workspace-card" :aria-label="t('repository.commitDetails')">
          <UiHeader class="workspace-card-header">
            <UiSubheading class="workspace-card-title">{{ t('repository.commitDetails') }}</UiSubheading>
            <UiBox v-if="selectedCommit" class="workspace-card-end">
              <UiButton class="history-diff-btn" @click="emit('preview', selectedCommit)">
                <UiIcon name="file-list-3-line" />
                <UiInline>{{ t('repository.viewDiff') }}</UiInline>
              </UiButton>
            </UiBox>
          </UiHeader>
          <UiBox class="workspace-scroll history-detail-body">
            <UiBox v-if="selectedCommit" class="history-summary">
              <UiSubheading class="history-detail-subject">{{ selectedCommit.subject }}</UiSubheading>
              <UiInline class="workspace-meta history-detail-meta">
                <UiIcon name="user-line" />
                <UiInline>{{ selectedCommit.author }}</UiInline>
              </UiInline>
              <UiInline class="workspace-meta history-detail-meta">
                <UiIcon name="time-line" />
                <UiTime :datetime="selectedCommit.date">{{ formatTime(selectedCommit.date) }}</UiTime>
              </UiInline>
              <UiBox class="history-hash-row">
                <UiInline class="workspace-ellipsis history-full-hash" :title="selectedCommit.hash">
                  {{ selectedCommit.hash }}
                </UiInline>
                <UiIconButton
                  class="workspace-card-icon-btn"
                  :icon="copied ? 'check-line' : 'file-copy-line'"
                  :label="t('repository.copyHash')"
                  @click="copyHash(selectedCommit.hash)"
                />
              </UiBox>
            </UiBox>
            <UiBox v-else class="workspace-empty-state">
              <UiIcon name="git-commit-line" />
              <UiInline>{{ t('repository.selectCommit') }}</UiInline>
            </UiBox>
          </UiBox>
        </UiSection>
      </template>
    </UiSplitPanel>
  </UiSection>
</template>

<style lang="less" scoped>
.history-toolbar {
  flex: none;
  padding: 6px 8px;
  border-bottom: 1px solid var(--border);
}

.history-list-body,
.history-detail-body {
  display: flex;
  flex-direction: column;
}

.history-item {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 2px;
  padding: 6px 8px;
}

.history-item-subject {
  font-size: 0.78rem;
  font-weight: 550;
}

.history-item-meta,
.history-detail-meta,
.history-hash-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.history-item-meta > .workspace-ellipsis {
  flex: 0 1 auto;
  color: inherit;
}

.history-hash-badge,
.history-full-hash {
  border-radius: var(--radius-sm);
  background: var(--sidebar-bg);
  font-family: ui-monospace, monospace;
}

.history-hash-badge {
  flex: none;
  padding: 1px 5px;
  font-size: 0.68rem;
}

.history-diff-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 26px;
  padding: 3px 8px;
  font-size: 0.72rem;
  white-space: nowrap;
}

.history-summary {
  display: grid;
  gap: 6px;
  min-width: 0;
  padding: 4px;
}

.history-detail-subject {
  color: var(--foreground);
  font-size: 0.82rem;
  font-weight: 600;
  line-height: 1.4;
  overflow-wrap: anywhere;
}

.history-detail-meta { overflow-wrap: anywhere; }

.history-full-hash {
  padding: 4px 6px;
  font-size: 0.73rem;
}
</style>
