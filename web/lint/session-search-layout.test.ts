import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { test } from 'node:test'
import { pathToFileURL } from 'node:url'

import less from 'less'
import { compileStyleAsync, parse } from 'vue/compiler-sfc'

const chromium = process.env.CHROMIUM_BIN
const web = join(import.meta.dirname, '..')
const scratch = join(web, '../.tmp')
const scopeId = 'data-v-search-fixture'

async function searchStyles() {
  const filename = join(web, 'src/app/style.less')
  const { css } = await less.render(readFileSync(filename, 'utf8'), { filename, paths: [join(web, 'node_modules')] })
  const component = join(web, 'src/shared/ui/UiSearchField.vue')
  const { descriptor } = parse(readFileSync(component, 'utf8'), { filename: component })
  const scoped = await Promise.all(descriptor.styles.map(style => compileStyleAsync({
    filename: component, source: style.content, id: scopeId, scoped: style.scoped, preprocessLang: style.lang,
  })))
  for (const style of scoped) assert.deepEqual(style.errors, [])
  return css + scoped.map(style => style.code).join('\n')
}

function measureSearch() {
  const frame = document.querySelector('.session-nav-search')
  const field = frame.querySelector('.search-field')
  const input = field.querySelector('input')
  const icon = field.querySelector('.ui-icon')
  const close = frame.querySelector('.session-nav-search-close')
  const closeIcon = close.querySelector('.btn-symbol')
  const compact = document.querySelector('.search-field--compact')
  const bounds = frame.getBoundingClientRect()
  const center = bounds.top + bounds.height / 2
  const closeBounds = close.getBoundingClientRect()
  const restShadows = [frame, field].map(element => getComputedStyle(element).boxShadow)

  input.focus()
  const focusRingVisible = [frame, field].some((element, index) => {
    const style = getComputedStyle(element)
    if (style.boxShadow !== restShadows[index] && style.boxShadow.includes('inset')) return true
    return style.outlineStyle !== 'none' && (element === frame || getComputedStyle(frame).overflow === 'visible')
  })

  function centered(element) {
    const rect = element.getBoundingClientRect()
    return Math.abs(rect.top + rect.height / 2 - center) < 0.5
  }

  const result = {
    fieldFits: field.getBoundingClientRect().height === bounds.height,
    searchIconCentered: centered(icon),
    inputCentered: centered(input),
    closeIconCentered: centered(closeIcon),
    closeTransparent: getComputedStyle(close).backgroundColor === 'rgba(0, 0, 0, 0)',
    closeFits: closeBounds.top >= bounds.top && closeBounds.bottom <= bounds.bottom && closeBounds.right <= bounds.right,
    focusRingVisible,
    compactHeight: compact.getBoundingClientRect().height,
  }
  document.querySelector('#result').textContent = JSON.stringify(result)
}

for (const width of [1200, 390]) {
  test(`search field layout at ${width}px`, { skip: !chromium }, async t => {
    assert.ok(chromium)
    const directory = mkdtempSync(join(scratch, 'session-search-'))
    t.after(() => rmSync(directory, { recursive: true, force: true }))
    const fixture = join(directory, 'search.html')
    writeFileSync(fixture, `<!doctype html><html lang="zh-CN" data-theme="light">
      <meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
      <style>${await searchStyles()}</style>
      <div class="session-nav-tools">
        <div class="session-nav-controls">
          <button class="btn btn-sm btn-ghost btn-icon icon-button" inert></button>
        </div>
        <div class="session-nav-search" data-open="true">
          <label class="input search-field" ${scopeId}>
            <svg class="ui-icon" style="width: 1em; height: 1em" aria-hidden="true"></svg>
            <input type="search" placeholder="搜索会话和项目" ${scopeId}>
          </label>
          <button class="btn btn-sm btn-ghost btn-icon icon-button session-nav-search-close" aria-label="关闭">
            <span class="btn-symbol">×</span>
          </button>
        </div>
      </div>
      <label class="input search-field search-field--compact" ${scopeId}>
        <input type="search" placeholder="搜索" ${scopeId}>
      </label>
      <pre id="result"></pre>
      <script>(${measureSearch.toString()})()</script>`)

    const html = execFileSync(chromium, [
      '--headless', '--disable-dev-shm-usage', '--no-first-run', '--no-default-browser-check', '--log-level=3',
      `--user-data-dir=${join(directory, 'profile')}`, `--window-size=${width},600`,
      '--dump-dom', pathToFileURL(fixture).href,
    ], { encoding: 'utf8', env: { ...process.env, TMPDIR: scratch, TMP: scratch, TEMP: scratch }, timeout: 15_000 })

    const output = html.match(/<pre id="result">([^<]+)<\/pre>/u)?.[1]
    assert.ok(output, 'Chromium did not report layout measurements')
    assert.deepEqual(JSON.parse(output), {
      fieldFits: true,
      searchIconCentered: true,
      inputCentered: true,
      closeIconCentered: true,
      closeTransparent: true,
      closeFits: true,
      focusRingVisible: true,
      compactHeight: 30,
    })
  })
}
