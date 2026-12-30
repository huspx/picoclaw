import { requestJson } from "@/api/http"

export type BackupProvider = "" | "webdav" | "s3"

export interface BackupEncryptionSettings {
  enabled: boolean
  kdf: string
  has_passphrase: boolean
}

export interface BackupWebDAVSettings {
  url: string
  username: string
  prefix: string
  allow_insecure_http: boolean
  allow_private_network: boolean
  has_password: boolean
}

export interface BackupS3Settings {
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key_id: string
  use_path_style: boolean
  allow_insecure_http: boolean
  allow_private_network: boolean
  has_secret_access_key: boolean
}

export interface BackupRemoteSettings {
  enabled: boolean
  provider: BackupProvider
  sync_memory: boolean
  sync_full: boolean
  retention: number
  auto_sync: boolean
  webdav: BackupWebDAVSettings
  s3: BackupS3Settings
}

export interface BackupSyncState {
  last_sync_at?: string
  last_status?: string
  last_error?: string
  last_uploaded: string[]
  provider?: string
  synced_files: string[]
  last_pruned: string[]
  skipped_plaintext?: string[]
}

export interface BackupSettingsResponse {
  encryption: BackupEncryptionSettings
  remote: BackupRemoteSettings
  sync_state: BackupSyncState
}

export interface BackupEncryptionUpdatePayload {
  enabled: boolean
  kdf: string
  passphrase?: string
  clear_passphrase?: boolean
}

export interface BackupWebDAVUpdatePayload {
  url: string
  username: string
  password?: string
  clear_password?: boolean
  prefix: string
  allow_insecure_http: boolean
  allow_private_network: boolean
}

export interface BackupS3UpdatePayload {
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key_id: string
  secret_access_key?: string
  clear_secret_access_key?: boolean
  use_path_style: boolean
  allow_insecure_http: boolean
  allow_private_network: boolean
}

export interface BackupRemoteUpdatePayload {
  enabled: boolean
  provider: BackupProvider
  sync_memory: boolean
  sync_full: boolean
  retention: number
  auto_sync: boolean
  webdav: BackupWebDAVUpdatePayload
  s3: BackupS3UpdatePayload
}

export interface BackupSettingsUpdatePayload {
  encryption?: BackupEncryptionUpdatePayload
  remote?: BackupRemoteUpdatePayload
}

export interface BackupRemoteTestResponse {
  ok: boolean
  provider: string
}

export interface BackupRemoteEntry {
  name: string
  size: number
  mod_time: string
  etag?: string
  encrypted: boolean
  scope?: string
}

export interface BackupRemoteListResponse {
  provider: string
  entries: BackupRemoteEntry[]
}

export interface BackupRemoteSyncResponse {
  provider: string
  uploaded: string[]
  skipped: string[]
  skipped_plaintext?: string[]
  pruned: string[]
  state: BackupSyncState
}

export interface BackupRemotePullResponse {
  ok: boolean
  name: string
  scope: string
  encrypted: boolean
}

export const backupApi = {
  getSettings: (signal?: AbortSignal) =>
    requestJson<BackupSettingsResponse>("/api/backup/settings", { signal }),
  updateSettings: (payload: BackupSettingsUpdatePayload) =>
    requestJson<BackupSettingsResponse>("/api/backup/settings", {
      method: "PUT",
      body: JSON.stringify(payload),
    }),
  testRemote: (remote?: BackupRemoteUpdatePayload) =>
    requestJson<BackupRemoteTestResponse>("/api/backup/remote/test", {
      method: "POST",
      body: JSON.stringify(remote ? { remote } : {}),
    }),
  listRemote: (signal?: AbortSignal) =>
    requestJson<BackupRemoteListResponse>("/api/backup/remote/list", {
      signal,
    }),
  syncRemote: () =>
    requestJson<BackupRemoteSyncResponse>("/api/backup/remote/sync", {
      method: "POST",
      body: JSON.stringify({}),
    }),
  pullRemote: (name: string) =>
    requestJson<BackupRemotePullResponse>("/api/backup/remote/pull", {
      method: "POST",
      body: JSON.stringify({ name }),
    }),
}
