import { useEffect, useRef, useState } from 'react'
import TrainingList from './screens/TrainingList.jsx'
import ActiveWorkout from './screens/ActiveWorkout.jsx'
import { DB_KEY, loadDb, saveDb } from './data/db.js'
import { createTraining } from './data/repository.js'
import { createSync } from './data/sync.js'

// Стили корневого контейнера живут здесь же, отдельного CSS-файла нет
const appStyle = {
  maxWidth: 640,
  margin: '0 auto',
  padding: 16,
  boxSizing: 'border-box',
}

const syncStatusStyle = {
  position: 'fixed',
  top: 8,
  right: 12,
  fontSize: '0.75rem',
  color: '#9aa0a6',
}

const syncStatusText = {
  syncing: 'синхронизация…',
  synced: 'сохранено на сервере',
  offline: 'нет связи с сервером',
  error: 'ошибка синхронизации',
}

export default function App() {
  // db — вся "база" в состоянии React
  const [db, setDb] = useState(loadDb)
  // null = список тренировок, число = id активной тренировки
  const [activeTrainingId, setActiveTrainingId] = useState(null)
  const [syncStatus, setSyncStatus] = useState(null)
  const syncRef = useRef(null)

  useEffect(() => {
    const sync = createSync({ onRemoteData: setDb, onStatus: setSyncStatus })
    syncRef.current = sync
    // Другая вкладка изменила базу — подхватываем, чтобы не сохранить поверх устаревший снимок
    function onStorage(e) {
      if (e.key === DB_KEY) setDb(loadDb())
    }
    window.addEventListener('storage', onStorage)
    return () => {
      sync.stop()
      window.removeEventListener('storage', onStorage)
    }
  }, [])

  // Тренировка могла исчезнуть после синхронизации с сервером — тогда показываем список
  const activeTrainingExists = activeTrainingId !== null && db.trainings.some((t) => t.id === activeTrainingId)

  // Все изменения базы идут через эту функцию + сразу сохраняются
  function updateDb(mutator) {
    setDb((prev) => {
      const next = structuredClone(prev)
      mutator(next)
      saveDb(next)
      return next
    })
    syncRef.current?.markDirty()
  }

  return (
    <div style={appStyle}>
      {syncStatus && <div style={syncStatusStyle}>{syncStatusText[syncStatus]}</div>}
      {!activeTrainingExists ? (
        <TrainingList
          db={db}
          onStart={() => {
            let id
            updateDb((d) => {
              id = createTraining(d)
            })
            setActiveTrainingId(id)
          }}
          onOpenTraining={(id) => setActiveTrainingId(id)}
        />
      ) : (
        <ActiveWorkout
          db={db}
          trainingId={activeTrainingId}
          updateDb={updateDb}
          onFinish={() => setActiveTrainingId(null)}
        />
      )}
    </div>
  )
}
