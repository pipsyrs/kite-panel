import { api } from './api'
import { holdPage } from './page'

const chunk = 2 << 20

export interface UploadedBackup {
  file?: string
  kind?: 'full' | 'site' | 'database' | 'panel' | 'plesk'
}

/** Uploads a backup in 2 MiB chunks. The server finds out from its content what it is a backup of. */
export async function uploadBackupFile(file: File, onSent: (bytes: number) => void, kind?: 'plesk'): Promise<UploadedBackup> {
  const release = holdPage()
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('')
  try {
    for (let off = 0; ; ) {
      const end = Math.min(off + chunk, file.size)
      const done = end >= file.size
      const q = new URLSearchParams({ name: file.name, id, offset: String(off), size: String(file.size), done: done ? '1' : '0', ...(kind && { kind }) })
      const res = await api.upload<UploadedBackup>(`/backups/upload?${q}`, file.slice(off, end))
      onSent(end)
      if (done) return res
      off = end
    }
  } finally {
    release()
  }
}
