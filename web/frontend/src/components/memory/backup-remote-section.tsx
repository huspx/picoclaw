import { useCallback, useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"

import {
  type BackupRemoteEntry,
  type BackupSyncState,
  backupApi,
} from "@/api/backup"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"
import { refreshGatewayState } from "@/store/gateway"

import {
  type BackupSettingsFormDraft,
  type BackupValidationCode,
  DEFAULT_BACKUP_KDF,
  MAX_BACKUP_REMOTE_RETENTION,
  backupSettingsToDraft,
  buildBackupRemotePayload,
  buildBackupSettingsPayload,
  formatBackupSize,
  isEncryptedBackupName,
  normalizeBackupProvider,
  remoteSyncBlockedByEncryption,
  validateBackupSettingsForm,
} from "./backup-remote-model"
import { isAbortError, useMemoryT } from "./memory-shared"

const VALIDATION_KEY_MAP: Record<BackupValidationCode, string> = {
  kdf_unsupported: "backupRemote.errors.kdfUnsupported",
  encryption_passphrase_required: "backupRemote.errors.passphraseRequired",
  encryption_passphrase_too_short: "backupRemote.errors.passphraseTooShort",
  retention_out_of_range: "backupRemote.errors.retentionOutOfRange",
  remote_sync_requires_encryption:
    "backupRemote.errors.remoteSyncRequiresEncryption",
  full_sync_requires_encryption:
    "backupRemote.errors.fullSyncRequiresEncryption",
  provider_required: "backupRemote.errors.providerRequired",
  webdav_url_required: "backupRemote.errors.webdavUrlRequired",
  webdav_url_invalid: "backupRemote.errors.webdavUrlInvalid",
  webdav_url_credentials: "backupRemote.errors.webdavUrlCredentials",
  webdav_url_insecure_http: "backupRemote.errors.webdavUrlInsecureHttp",
  webdav_url_http_requires_private:
    "backupRemote.errors.webdavUrlHttpRequiresPrivate",
  webdav_url_http_public_ip: "backupRemote.errors.webdavUrlHttpPublicIp",
  s3_bucket_required: "backupRemote.errors.s3BucketRequired",
  s3_access_key_required: "backupRemote.errors.s3AccessKeyRequired",
  s3_secret_key_required: "backupRemote.errors.s3SecretKeyRequired",
  s3_endpoint_invalid: "backupRemote.errors.s3EndpointInvalid",
  s3_endpoint_credentials: "backupRemote.errors.s3EndpointCredentials",
  s3_endpoint_insecure_http: "backupRemote.errors.s3EndpointInsecureHttp",
  s3_endpoint_http_requires_private:
    "backupRemote.errors.s3EndpointHttpRequiresPrivate",
  s3_endpoint_http_public_ip: "backupRemote.errors.s3EndpointHttpPublicIp",
}

function formatIsoTime(raw?: string): string {
  if (!raw) return "-"
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) return raw
  return date.toLocaleString()
}

export function BackupRemoteSection({
  onError,
  onNotice,
  onPulled,
  onEncryptionChange,
}: {
  onError: (v: string) => void
  onNotice: (v: string) => void
  onPulled?: () => void | Promise<void>
  onEncryptionChange?: (active: boolean) => void
}) {
  const mt = useMemoryT()
  const { t } = useTranslation()
  const [draft, setDraft] = useState<BackupSettingsFormDraft | null>(null)
  const [syncState, setSyncState] = useState<BackupSyncState | null>(null)
  const [savedRemoteEnabled, setSavedRemoteEnabled] = useState(false)
  const [remoteEntries, setRemoteEntries] = useState<BackupRemoteEntry[]>([])
  const [remoteLoaded, setRemoteLoaded] = useState(false)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [listing, setListing] = useState(false)
  const [pullingName, setPullingName] = useState<string | null>(null)

  const settingsAbortRef = useRef<AbortController | null>(null)
  const settingsSeqRef = useRef(0)
  const listAbortRef = useRef<AbortController | null>(null)
  const listSeqRef = useRef(0)

  const loadSettings = useCallback(() => {
    settingsAbortRef.current?.abort()
    const controller = new AbortController()
    settingsAbortRef.current = controller
    const seq = ++settingsSeqRef.current
    setLoading(true)
    return backupApi
      .getSettings(controller.signal)
      .then((res) => {
        if (controller.signal.aborted || seq !== settingsSeqRef.current) return
        setDraft(backupSettingsToDraft(res))
        setSyncState(res.sync_state)
        setSavedRemoteEnabled(res.remote.enabled)
        onEncryptionChange?.(
          res.encryption.enabled && res.encryption.has_passphrase,
        )
      })
      .catch((e: unknown) => {
        if (
          isAbortError(e) ||
          controller.signal.aborted ||
          seq !== settingsSeqRef.current
        ) {
          return
        }
        onError((e as Error).message)
      })
      .finally(() => {
        if (!controller.signal.aborted && seq === settingsSeqRef.current) {
          setLoading(false)
        }
      })
  }, [onEncryptionChange, onError])

  useEffect(() => {
    void loadSettings()
    return () => {
      settingsAbortRef.current?.abort()
      listAbortRef.current?.abort()
    }
  }, [loadSettings])

  const loadRemoteList = useCallback(() => {
    listAbortRef.current?.abort()
    const controller = new AbortController()
    listAbortRef.current = controller
    const seq = ++listSeqRef.current
    setListing(true)
    return backupApi
      .listRemote(controller.signal)
      .then((res) => {
        if (controller.signal.aborted || seq !== listSeqRef.current) return
        setRemoteEntries(res.entries ?? [])
        setRemoteLoaded(true)
      })
      .catch((e: unknown) => {
        if (
          isAbortError(e) ||
          controller.signal.aborted ||
          seq !== listSeqRef.current
        ) {
          return
        }
        onError((e as Error).message)
      })
      .finally(() => {
        if (!controller.signal.aborted && seq === listSeqRef.current) {
          setListing(false)
        }
      })
  }, [onError])

  if (loading && !draft) {
    return (
      <div className="rounded-lg border p-3 text-sm">
        <p className="text-muted-foreground text-xs">{mt("common.loading")}</p>
      </div>
    )
  }

  if (!draft) {
    return (
      <div className="rounded-lg border p-3 text-sm">
        <div className="flex items-center justify-between gap-2">
          <div className="font-medium">{mt("backupRemote.title")}</div>
          <Button
            size="sm"
            variant="outline"
            onClick={() => void loadSettings()}
          >
            {mt("backupRemote.retryLoad")}
          </Button>
        </div>
      </div>
    )
  }

  const validationIssues = validateBackupSettingsForm(draft)
  const remoteSyncBlocked = remoteSyncBlockedByEncryption(draft)
  const skippedPlaintext = syncState?.skipped_plaintext ?? []
  const hasValidationErrors = validationIssues.length > 0
  const provider = normalizeBackupProvider(draft.remote.provider)
  const remoteBusy =
    saving || testing || syncing || listing || pullingName !== null

  const patchEncryption = (
    patch: Partial<BackupSettingsFormDraft["encryption"]>,
  ) => {
    setDraft((prev) =>
      prev ? { ...prev, encryption: { ...prev.encryption, ...patch } } : prev,
    )
  }

  const patchRemote = (patch: Partial<BackupSettingsFormDraft["remote"]>) => {
    setDraft((prev) =>
      prev ? { ...prev, remote: { ...prev.remote, ...patch } } : prev,
    )
  }

  const patchWebDAV = (
    patch: Partial<BackupSettingsFormDraft["remote"]["webdav"]>,
  ) => {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            remote: {
              ...prev.remote,
              webdav: { ...prev.remote.webdav, ...patch },
            },
          }
        : prev,
    )
  }

  const patchS3 = (patch: Partial<BackupSettingsFormDraft["remote"]["s3"]>) => {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            remote: {
              ...prev.remote,
              s3: { ...prev.remote.s3, ...patch },
            },
          }
        : prev,
    )
  }

  const handleSave = () => {
    if (saving || hasValidationErrors) return
    setSaving(true)
    backupApi
      .updateSettings(buildBackupSettingsPayload(draft))
      .then(async (res) => {
        setDraft(backupSettingsToDraft(res))
        setSyncState(res.sync_state)
        setSavedRemoteEnabled(res.remote.enabled)
        onEncryptionChange?.(
          res.encryption.enabled && res.encryption.has_passphrase,
        )
        const gateway = await refreshGatewayState({ force: true })
        showSaveSuccessOrRestartToast(
          t,
          mt("backupRemote.saved"),
          mt("title"),
          gateway?.restartRequired === true,
        )
      })
      .catch((e: Error) => onError(e.message))
      .finally(() => setSaving(false))
  }

  const handleTest = () => {
    if (testing || !provider) return
    setTesting(true)
    backupApi
      .testRemote(buildBackupRemotePayload(draft))
      .then((res) => {
        onNotice(
          mt("backupRemote.testOk", { provider: res.provider || provider }),
        )
      })
      .catch((e: Error) => onError(e.message))
      .finally(() => setTesting(false))
  }

  const handleSync = () => {
    if (syncing || !savedRemoteEnabled) return
    setSyncing(true)
    backupApi
      .syncRemote()
      .then((res) => {
        setSyncState(res.state)
        onNotice(
          mt("backupRemote.syncDone", {
            uploaded: res.uploaded?.length ?? 0,
            skipped: res.skipped?.length ?? 0,
            pruned: res.pruned?.length ?? 0,
          }),
        )
        void loadRemoteList()
      })
      .catch((e: Error) => {
        onError(e.message)
        void loadSettings()
      })
      .finally(() => setSyncing(false))
  }

  const handlePull = (name: string) => {
    if (pullingName !== null || !savedRemoteEnabled) return
    setPullingName(name)
    backupApi
      .pullRemote(name)
      .then(async (res) => {
        onNotice(mt("backupRemote.pullDone", { name: res.name }))
        if (onPulled) {
          await onPulled()
        }
      })
      .catch((e: Error) => onError(e.message))
      .finally(() => setPullingName(null))
  }

  return (
    <div className="flex flex-col gap-3 rounded-lg border p-3 text-sm">
      <div>
        <div className="font-medium">{mt("backupRemote.title")}</div>
        <p className="text-muted-foreground mt-1 text-xs">
          {mt("backupRemote.description")}
        </p>
      </div>

      {/* 备份加密设置区 */}
      <div className="space-y-2 rounded-md border p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-medium">
            {mt("backupRemote.encryptionTitle")}
          </div>
          {draft.encryption.hasPassphrase &&
          !draft.encryption.clearPassphrase ? (
            <Badge variant="secondary">
              {mt("backupRemote.secretConfigured")}
            </Badge>
          ) : (
            <Badge variant="outline">
              {mt("backupRemote.secretNotConfigured")}
            </Badge>
          )}
        </div>
        <p className="text-muted-foreground text-xs">
          {mt("backupRemote.encryptionHint")}
        </p>
        <label className="flex items-center justify-between text-xs">
          <span>{mt("backupRemote.encryptionEnabled")}</span>
          <input
            type="checkbox"
            checked={draft.encryption.enabled}
            onChange={(e) => patchEncryption({ enabled: e.target.checked })}
          />
        </label>
        <label className="block text-xs">
          {mt("backupRemote.encryptionKdf")}
          <select
            className="border-input bg-background mt-1 h-9 w-full rounded-md border px-3 text-sm"
            value={draft.encryption.kdf || DEFAULT_BACKUP_KDF}
            onChange={(e) => patchEncryption({ kdf: e.target.value })}
          >
            <option value={DEFAULT_BACKUP_KDF}>argon2id</option>
          </select>
        </label>
        <div className="space-y-1">
          <div className="flex items-center justify-between gap-2">
            <label className="text-xs" htmlFor="backup-encryption-passphrase">
              {mt("backupRemote.encryptionPassphrase")}
            </label>
            {draft.encryption.hasPassphrase && (
              <label className="flex items-center gap-1.5 text-xs">
                <input
                  type="checkbox"
                  checked={draft.encryption.clearPassphrase}
                  onChange={(e) =>
                    patchEncryption({
                      clearPassphrase: e.target.checked,
                      passphrase: e.target.checked
                        ? ""
                        : draft.encryption.passphrase,
                    })
                  }
                />
                <span>{mt("backupRemote.clearPassphrase")}</span>
              </label>
            )}
          </div>
          <Input
            id="backup-encryption-passphrase"
            type="password"
            autoComplete="new-password"
            disabled={draft.encryption.clearPassphrase}
            value={draft.encryption.passphrase}
            placeholder={
              draft.encryption.hasPassphrase
                ? mt("backupRemote.passphraseKeepPlaceholder")
                : mt("backupRemote.passphrasePlaceholder")
            }
            onChange={(e) =>
              patchEncryption({
                passphrase: e.target.value,
                clearPassphrase: false,
              })
            }
          />
          <p className="text-muted-foreground text-xs">
            {mt("backupRemote.encryptionPassphraseHint")}
          </p>
        </div>
      </div>

      {/* 远端同步设置区 */}
      <div className="space-y-2 rounded-md border p-3">
        <div className="font-medium">{mt("backupRemote.remoteTitle")}</div>
        <p className="text-muted-foreground text-xs">
          {mt("backupRemote.remoteHint")}
        </p>
        <label className="flex items-center justify-between text-xs">
          <span>{mt("backupRemote.remoteEnabled")}</span>
          <input
            type="checkbox"
            checked={draft.remote.enabled}
            onChange={(e) => patchRemote({ enabled: e.target.checked })}
          />
        </label>
        <label className="block text-xs">
          {mt("backupRemote.provider")}
          <select
            className="border-input bg-background mt-1 h-9 w-full rounded-md border px-3 text-sm"
            value={provider}
            onChange={(e) =>
              patchRemote({
                provider: normalizeBackupProvider(e.target.value),
              })
            }
          >
            <option value="">{mt("backupRemote.providerUnset")}</option>
            <option value="webdav">WebDAV</option>
            <option value="s3">S3</option>
          </select>
        </label>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <label className="flex items-center justify-between rounded-md border px-3 py-2 text-xs">
            <span>{mt("backupRemote.syncMemory")}</span>
            <input
              type="checkbox"
              checked={draft.remote.syncMemory}
              onChange={(e) => patchRemote({ syncMemory: e.target.checked })}
            />
          </label>
          <label className="flex items-center justify-between rounded-md border px-3 py-2 text-xs">
            <span>{mt("backupRemote.syncFull")}</span>
            <input
              type="checkbox"
              checked={draft.remote.syncFull}
              onChange={(e) => patchRemote({ syncFull: e.target.checked })}
            />
          </label>
          <label className="flex items-center justify-between rounded-md border px-3 py-2 text-xs">
            <span>{mt("backupRemote.autoSync")}</span>
            <input
              type="checkbox"
              checked={draft.remote.autoSync}
              onChange={(e) => patchRemote({ autoSync: e.target.checked })}
            />
          </label>
          <label className="block text-xs">
            {mt("backupRemote.retention")}
            <Input
              type="number"
              min={1}
              max={MAX_BACKUP_REMOTE_RETENTION}
              className="mt-1"
              value={draft.remote.retention}
              onChange={(e) =>
                patchRemote({ retention: Number(e.target.value) })
              }
            />
          </label>
        </div>

        {remoteSyncBlocked && (
          <div className="rounded-md border border-red-500/40 bg-red-500/10 p-2 text-xs text-red-700 dark:text-red-300">
            {mt("backupRemote.remoteSyncEncryptionWarning")}
          </div>
        )}

        {provider === "webdav" && (
          <div className="space-y-2 rounded-md border p-3">
            <div className="text-xs font-medium">
              {mt("backupRemote.webdavTitle")}
            </div>
            <label className="block text-xs">
              {mt("backupRemote.webdavUrl")}
              <Input
                className="mt-1"
                value={draft.remote.webdav.url}
                placeholder="https://dav.example.com/picoclaw"
                onChange={(e) => patchWebDAV({ url: e.target.value })}
              />
            </label>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <label className="block text-xs">
                {mt("backupRemote.webdavUsername")}
                <Input
                  className="mt-1"
                  autoComplete="off"
                  value={draft.remote.webdav.username}
                  onChange={(e) => patchWebDAV({ username: e.target.value })}
                />
              </label>
              <label className="block text-xs">
                {mt("backupRemote.prefix")}
                <Input
                  className="mt-1"
                  value={draft.remote.webdav.prefix}
                  placeholder="backups/picoclaw"
                  onChange={(e) => patchWebDAV({ prefix: e.target.value })}
                />
              </label>
            </div>
            <div className="space-y-1">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <label className="text-xs" htmlFor="backup-webdav-password">
                    {mt("backupRemote.webdavPassword")}
                  </label>
                  {draft.remote.webdav.hasPassword &&
                    !draft.remote.webdav.clearPassword && (
                      <Badge variant="secondary">
                        {mt("backupRemote.secretConfigured")}
                      </Badge>
                    )}
                </div>
                {draft.remote.webdav.hasPassword && (
                  <label className="flex items-center gap-1.5 text-xs">
                    <input
                      type="checkbox"
                      checked={draft.remote.webdav.clearPassword}
                      onChange={(e) =>
                        patchWebDAV({
                          clearPassword: e.target.checked,
                          password: e.target.checked
                            ? ""
                            : draft.remote.webdav.password,
                        })
                      }
                    />
                    <span>{mt("backupRemote.clearSecret")}</span>
                  </label>
                )}
              </div>
              <Input
                id="backup-webdav-password"
                type="password"
                autoComplete="new-password"
                disabled={draft.remote.webdav.clearPassword}
                value={draft.remote.webdav.password}
                placeholder={
                  draft.remote.webdav.hasPassword
                    ? mt("backupRemote.secretKeepPlaceholder")
                    : mt("backupRemote.secretPlaceholder")
                }
                onChange={(e) =>
                  patchWebDAV({
                    password: e.target.value,
                    clearPassword: false,
                  })
                }
              />
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <label className="flex items-center justify-between text-xs">
                <span>{mt("backupRemote.allowInsecureHttp")}</span>
                <input
                  type="checkbox"
                  checked={draft.remote.webdav.allowInsecureHttp}
                  onChange={(e) =>
                    patchWebDAV({ allowInsecureHttp: e.target.checked })
                  }
                />
              </label>
              <label className="flex items-center justify-between text-xs">
                <span>{mt("backupRemote.allowPrivateNetwork")}</span>
                <input
                  type="checkbox"
                  checked={draft.remote.webdav.allowPrivateNetwork}
                  onChange={(e) =>
                    patchWebDAV({ allowPrivateNetwork: e.target.checked })
                  }
                />
              </label>
            </div>
            <p className="text-muted-foreground text-xs">
              {mt("backupRemote.allowInsecureHttpHint")}
            </p>
          </div>
        )}

        {provider === "s3" && (
          <div className="space-y-2 rounded-md border p-3">
            <div className="text-xs font-medium">
              {mt("backupRemote.s3Title")}
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <label className="block text-xs">
                {mt("backupRemote.s3Endpoint")}
                <Input
                  className="mt-1"
                  value={draft.remote.s3.endpoint}
                  placeholder="https://s3.amazonaws.com"
                  onChange={(e) => patchS3({ endpoint: e.target.value })}
                />
              </label>
              <label className="block text-xs">
                {mt("backupRemote.s3Region")}
                <Input
                  className="mt-1"
                  value={draft.remote.s3.region}
                  placeholder="us-east-1"
                  onChange={(e) => patchS3({ region: e.target.value })}
                />
              </label>
              <label className="block text-xs">
                {mt("backupRemote.s3Bucket")}
                <Input
                  className="mt-1"
                  value={draft.remote.s3.bucket}
                  onChange={(e) => patchS3({ bucket: e.target.value })}
                />
              </label>
              <label className="block text-xs">
                {mt("backupRemote.prefix")}
                <Input
                  className="mt-1"
                  value={draft.remote.s3.prefix}
                  placeholder="backups/picoclaw"
                  onChange={(e) => patchS3({ prefix: e.target.value })}
                />
              </label>
            </div>
            <label className="block text-xs">
              {mt("backupRemote.s3AccessKeyId")}
              <Input
                className="mt-1"
                autoComplete="off"
                value={draft.remote.s3.accessKeyId}
                onChange={(e) => patchS3({ accessKeyId: e.target.value })}
              />
            </label>
            <div className="space-y-1">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <label className="text-xs" htmlFor="backup-s3-secret-key">
                    {mt("backupRemote.s3SecretAccessKey")}
                  </label>
                  {draft.remote.s3.hasSecretAccessKey &&
                    !draft.remote.s3.clearSecretAccessKey && (
                      <Badge variant="secondary">
                        {mt("backupRemote.secretConfigured")}
                      </Badge>
                    )}
                </div>
                {draft.remote.s3.hasSecretAccessKey && (
                  <label className="flex items-center gap-1.5 text-xs">
                    <input
                      type="checkbox"
                      checked={draft.remote.s3.clearSecretAccessKey}
                      onChange={(e) =>
                        patchS3({
                          clearSecretAccessKey: e.target.checked,
                          secretAccessKey: e.target.checked
                            ? ""
                            : draft.remote.s3.secretAccessKey,
                        })
                      }
                    />
                    <span>{mt("backupRemote.clearSecret")}</span>
                  </label>
                )}
              </div>
              <Input
                id="backup-s3-secret-key"
                type="password"
                autoComplete="new-password"
                disabled={draft.remote.s3.clearSecretAccessKey}
                value={draft.remote.s3.secretAccessKey}
                placeholder={
                  draft.remote.s3.hasSecretAccessKey
                    ? mt("backupRemote.secretKeepPlaceholder")
                    : mt("backupRemote.secretPlaceholder")
                }
                onChange={(e) =>
                  patchS3({
                    secretAccessKey: e.target.value,
                    clearSecretAccessKey: false,
                  })
                }
              />
            </div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <label className="flex items-center justify-between text-xs">
                <span>{mt("backupRemote.s3UsePathStyle")}</span>
                <input
                  type="checkbox"
                  checked={draft.remote.s3.usePathStyle}
                  onChange={(e) => patchS3({ usePathStyle: e.target.checked })}
                />
              </label>
              <label className="flex items-center justify-between text-xs">
                <span>{mt("backupRemote.allowInsecureHttp")}</span>
                <input
                  type="checkbox"
                  checked={draft.remote.s3.allowInsecureHttp}
                  onChange={(e) =>
                    patchS3({ allowInsecureHttp: e.target.checked })
                  }
                />
              </label>
              <label className="flex items-center justify-between text-xs">
                <span>{mt("backupRemote.allowPrivateNetwork")}</span>
                <input
                  type="checkbox"
                  checked={draft.remote.s3.allowPrivateNetwork}
                  onChange={(e) =>
                    patchS3({ allowPrivateNetwork: e.target.checked })
                  }
                />
              </label>
            </div>
            <p className="text-muted-foreground text-xs">
              {mt("backupRemote.allowInsecureHttpHint")}
            </p>
          </div>
        )}

        {hasValidationErrors && (
          <ul className="list-disc space-y-0.5 rounded-md border border-amber-500/40 bg-amber-500/10 py-2 pr-3 pl-6 text-xs text-amber-800 dark:text-amber-200">
            {validationIssues.map((code) => (
              <li key={code}>{mt(VALIDATION_KEY_MAP[code])}</li>
            ))}
          </ul>
        )}

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <Button onClick={handleSave} disabled={saving || hasValidationErrors}>
            {saving ? mt("backupRemote.saving") : mt("backupRemote.save")}
          </Button>
          <Button
            variant="outline"
            disabled={remoteBusy || !provider}
            onClick={handleTest}
          >
            {testing ? mt("backupRemote.testing") : mt("backupRemote.testBtn")}
          </Button>
        </div>
      </div>

      {/* 远端操作与状态区 */}
      <div className="space-y-2 rounded-md border p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-medium">{mt("backupRemote.statusTitle")}</div>
          {syncState?.last_status && (
            <Badge
              variant={
                syncState.last_status === "error" ? "destructive" : "secondary"
              }
            >
              {syncState.last_status}
            </Badge>
          )}
        </div>
        <div className="text-muted-foreground space-y-1 text-xs">
          <div>
            {mt("backupRemote.lastSyncAt", {
              time: formatIsoTime(syncState?.last_sync_at),
            })}
          </div>
          {syncState?.provider && (
            <div>
              {mt("backupRemote.lastSyncProvider", {
                provider: syncState.provider,
              })}
            </div>
          )}
          {syncState?.last_error && (
            <div className="text-red-600 dark:text-red-400">
              {mt("backupRemote.lastSyncError", {
                error: syncState.last_error,
              })}
            </div>
          )}
          {(syncState?.last_uploaded?.length ?? 0) > 0 && (
            <div className="break-all">
              {mt("backupRemote.lastUploaded", {
                items: syncState?.last_uploaded.join(", ") ?? "",
              })}
            </div>
          )}
          {(syncState?.last_pruned?.length ?? 0) > 0 && (
            <div className="break-all">
              {mt("backupRemote.lastPruned", {
                items: syncState?.last_pruned.join(", ") ?? "",
              })}
            </div>
          )}
        </div>
        {skippedPlaintext.length > 0 && (
          <div className="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-xs text-amber-800 dark:text-amber-200">
            <div className="font-medium">
              {mt("backupRemote.skippedPlaintextWarning", {
                count: skippedPlaintext.length,
              })}
            </div>
            <ul className="mt-1 list-disc space-y-0.5 pl-4 font-mono break-all">
              {skippedPlaintext.map((name) => (
                <li key={name}>{name}</li>
              ))}
            </ul>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            disabled={remoteBusy || !savedRemoteEnabled}
            onClick={handleSync}
          >
            {syncing ? mt("backupRemote.syncing") : mt("backupRemote.syncNow")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={remoteBusy || !savedRemoteEnabled}
            onClick={() => void loadRemoteList()}
          >
            {listing
              ? mt("backupRemote.listing")
              : mt("backupRemote.refreshList")}
          </Button>
          {!savedRemoteEnabled && (
            <span className="text-muted-foreground text-xs">
              {mt("backupRemote.enableAndSaveFirst")}
            </span>
          )}
        </div>

        <div className="mt-2 flex flex-col gap-2">
          {remoteLoaded && remoteEntries.length === 0 && (
            <p className="text-muted-foreground text-xs">
              {mt("backupRemote.remoteEmpty")}
            </p>
          )}
          {remoteEntries.map((entry) => {
            const encrypted =
              entry.encrypted || isEncryptedBackupName(entry.name)
            return (
              <div key={entry.name} className="rounded-md border p-2 text-xs">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono break-all">{entry.name}</span>
                  {entry.scope && (
                    <Badge variant="outline">{entry.scope}</Badge>
                  )}
                  {encrypted && (
                    <Badge variant="secondary">
                      {mt("backupRemote.encryptedBadge")}
                    </Badge>
                  )}
                </div>
                <div className="text-muted-foreground mt-1">
                  {formatIsoTime(entry.mod_time)} ·{" "}
                  {formatBackupSize(entry.size)}
                </div>
                <div className="mt-2">
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={remoteBusy || !savedRemoteEnabled}
                    onClick={() => handlePull(entry.name)}
                  >
                    {pullingName === entry.name
                      ? mt("backupRemote.pulling")
                      : mt("backupRemote.pullBtn")}
                  </Button>
                </div>
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
