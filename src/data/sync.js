// Синхронизация "базы" с Go-бэкендом (backend/).
// localStorage остаётся основным хранилищем: приложение работает и без сети,
// а изменения отправляются на сервер, как только он доступен.
//
// Протокол: сервер хранит весь снимок базы и номер ревизии.
// PUT /api/data с baseRevision принимается, только если ревизия совпадает с серверной,
// иначе 409 + актуальные данные сервера. При конфликте побеждает сервер,
// а локальная копия сохраняется в localStorage под ключом gymgym-data-conflict-<время>.

import { loadDb, saveDb } from './db.js'

const SYNC_KEY = 'gymgym-sync'
const API_URL = (import.meta.env.VITE_API_URL ?? '').replace(/\/$/, '') + '/api/data'
const PUSH_DELAY_MS = 800
const POLL_INTERVAL_MS = 30_000

function hasData(db) {
  return db.trainings.length > 0 || db.sets.length > 0 || db.exercises.length > 0
}

// { revision: последняя ревизия сервера, с которой совпадают локальные данные; dirty: есть неотправленные изменения }
function loadSyncState() {
  try {
    const raw = localStorage.getItem(SYNC_KEY)
    if (raw) return JSON.parse(raw)
  } catch {
    // повреждённое состояние — начинаем заново
  }
  // Первый запуск с синхронизацией: уже накопленные локальные данные нужно отправить
  return { revision: 0, dirty: hasData(loadDb()) }
}

function toDb(snapshot) {
  const { trainings, exercises, sets, nextId } = snapshot
  return { trainings, exercises, sets, nextId }
}

async function fetchRemote() {
  const res = await fetch(API_URL)
  if (!res.ok) throw new Error(`GET ${API_URL}: ${res.status}`)
  return res.json()
}

async function pushRemote(db, baseRevision) {
  const res = await fetch(API_URL, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ baseRevision, ...db }),
  })
  if (res.status === 409) return { conflict: true, remote: await res.json() }
  if (!res.ok) throw new Error(`PUT ${API_URL}: ${res.status} ${await res.text()}`)
  return { conflict: false, revision: (await res.json()).revision }
}

// Создаёт движок синхронизации.
// onRemoteData(db) — вызывается, когда данные пришли с сервера и уже сохранены в localStorage.
// onStatus(status) — 'syncing' | 'synced' | 'offline' | 'error'.
export function createSync({ onRemoteData, onStatus }) {
  let changeSeq = 0
  let running = false
  let rerun = false
  let stopped = false
  let pushTimer = null

  // Состояние всегда читаем из localStorage: его же видят другие вкладки и экземпляры движка
  function saveState(state) {
    localStorage.setItem(SYNC_KEY, JSON.stringify(state))
  }

  function adopt(snapshot) {
    const db = toDb(snapshot)
    saveDb(db)
    saveState({ revision: snapshot.revision, dirty: false })
    onRemoteData(db)
  }

  // Перед заменой локальных данных серверными сохраняем локальную копию, если они различаются
  function backupLocal(snapshot) {
    const current = loadDb()
    if (JSON.stringify(current) === JSON.stringify(toDb(snapshot))) return
    const key = `gymgym-data-conflict-${new Date().toISOString()}`
    localStorage.setItem(key, JSON.stringify(current))
    console.warn(`gymgym: конфликт синхронизации, локальные данные сохранены в localStorage["${key}"]`)
  }

  async function syncNow() {
    if (stopped) return
    if (running) {
      rerun = true
      return
    }
    running = true
    onStatus('syncing')
    try {
      let state = loadSyncState()
      if (!state.dirty) {
        const before = state
        const remote = await fetchRemote()
        if (stopped) return
        state = loadSyncState()
        if (state.revision !== before.revision) {
          // Пока шёл запрос, другая вкладка синхронизировалась — ответ мог устареть
        } else if (remote.revision === 0 && state.revision > 0) {
          // Базу сервера пересоздали и она пуста — заливаем локальные данные
          state = { revision: 0, dirty: true }
          saveState(state)
        } else if (state.dirty) {
          // Пока шёл запрос, данные изменили локально — отправим их ниже
        } else if (remote.revision < state.revision) {
          // Базу пересоздали, и другое устройство уже записало туда данные — это конфликт
          backupLocal(remote)
          adopt(remote)
          state = loadSyncState()
        } else if (remote.revision !== state.revision) {
          adopt(remote)
          state = loadSyncState()
        }
      }
      if (state.dirty) {
        const seq = changeSeq
        const local = loadDb()
        const result = await pushRemote(local, state.revision)
        if (stopped) return
        if (result.conflict) {
          backupLocal(result.remote)
          adopt(result.remote)
        } else {
          saveState({ revision: result.revision, dirty: seq !== changeSeq })
        }
      }
      onStatus(loadSyncState().dirty ? 'syncing' : 'synced')
    } catch (err) {
      if (stopped) return
      console.warn('gymgym: синхронизация не удалась', err)
      onStatus(err instanceof TypeError ? 'offline' : 'error')
    } finally {
      running = false
      if (rerun && !stopped) {
        rerun = false
        syncNow()
      }
    }
  }

  // Вызывать после каждого локального изменения базы
  function markDirty() {
    changeSeq++
    saveState({ ...loadSyncState(), dirty: true })
    clearTimeout(pushTimer)
    pushTimer = setTimeout(syncNow, PUSH_DELAY_MS)
  }

  function onVisible() {
    if (document.visibilityState === 'visible') syncNow()
  }

  window.addEventListener('online', syncNow)
  document.addEventListener('visibilitychange', onVisible)
  const pollTimer = setInterval(syncNow, POLL_INTERVAL_MS)
  syncNow()

  function stop() {
    stopped = true
    clearTimeout(pushTimer)
    clearInterval(pollTimer)
    window.removeEventListener('online', syncNow)
    document.removeEventListener('visibilitychange', onVisible)
  }

  return { markDirty, syncNow, stop }
}
