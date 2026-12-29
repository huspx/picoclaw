import assert from "node:assert/strict"
import { afterEach, beforeEach, describe, it } from "node:test"

import { type BackupSettingsResponse, backupApi } from "@/api/backup"
import {
  DEFAULT_BACKUP_KDF,
  DEFAULT_BACKUP_REMOTE_RETENTION,
  backupSettingsToDraft,
  buildBackupRemotePayload,
  buildBackupSettingsPayload,
  formatBackupSize,
  fullSyncBlockedByEncryption,
  isEncryptedBackupName,
  validateBackupSettingsForm,
} from "@/components/memory/backup-remote-model"
import { memoryApi } from "@/lib/memory-api"

function makeSettingsResponse(
  overrides?: Partial<BackupSettingsResponse>,
): BackupSettingsResponse {
  return {
    encryption: {
      enabled: false,
      kdf: "argon2id",
      has_passphrase: false,
    },
    remote: {
      enabled: false,
      provider: "",
      sync_memory: true,
      sync_full: false,
      retention: 5,
      auto_sync: false,
      webdav: {
        url: "",
        username: "",
        prefix: "",
        allow_insecure_http: false,
        allow_private_network: false,
        has_password: false,
      },
      s3: {
        endpoint: "",
        region: "",
        bucket: "",
        prefix: "",
        access_key_id: "",
        use_path_style: false,
        allow_insecure_http: false,
        allow_private_network: false,
        has_secret_access_key: false,
      },
    },
    sync_state: {
      last_uploaded: [],
      synced_files: [],
      last_pruned: [],
    },
    ...overrides,
  }
}

describe("backup-remote-model", () => {
  it("detects encrypted backup archive names case-insensitively", () => {
    assert.equal(
      isEncryptedBackupName("memory-backup-20260101.tar.gz.enc"),
      true,
    )
    assert.equal(isEncryptedBackupName("  FULL-BACKUP.TAR.GZ.ENC  "), true)
    assert.equal(isEncryptedBackupName("memory-backup-20260101.tar.gz"), false)
    assert.equal(isEncryptedBackupName("notes.enc"), false)
  })

  it("maps settings response to draft without echoing secrets and applies safe defaults", () => {
    const draft = backupSettingsToDraft(
      makeSettingsResponse({
        encryption: { enabled: true, kdf: "", has_passphrase: true },
        remote: {
          enabled: true,
          provider: "webdav",
          sync_memory: true,
          sync_full: false,
          retention: 0,
          auto_sync: true,
          webdav: {
            url: "https://dav.example.com/root",
            username: "alice",
            prefix: "picoclaw",
            allow_insecure_http: false,
            allow_private_network: false,
            has_password: true,
          },
          s3: {
            endpoint: "",
            region: "us-east-1",
            bucket: "my-bucket",
            prefix: "",
            access_key_id: "AKIA",
            use_path_style: true,
            allow_insecure_http: false,
            allow_private_network: false,
            has_secret_access_key: true,
          },
        },
      }),
    )

    assert.equal(draft.encryption.kdf, DEFAULT_BACKUP_KDF)
    assert.equal(draft.encryption.passphrase, "")
    assert.equal(draft.encryption.hasPassphrase, true)
    assert.equal(draft.remote.retention, DEFAULT_BACKUP_REMOTE_RETENTION)
    assert.equal(draft.remote.webdav.password, "")
    assert.equal(draft.remote.webdav.hasPassword, true)
    assert.equal(draft.remote.s3.secretAccessKey, "")
    assert.equal(draft.remote.s3.hasSecretAccessKey, true)
  })

  it("enforces full-backup encryption policy (口径 1)", () => {
    const base = backupSettingsToDraft(makeSettingsResponse())
    base.remote.enabled = true
    base.remote.provider = "webdav"
    base.remote.webdav.url = "https://dav.example.com/backups"
    base.remote.syncFull = true

    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "full_sync_requires_encryption",
      ),
    )

    base.encryption.enabled = true
    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "encryption_passphrase_required",
      ),
    )

    base.encryption.passphrase = "1234567"
    assert.equal(fullSyncBlockedByEncryption(base), false)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "encryption_passphrase_too_short",
      ),
    )

    // 8 Unicode code points pass length validation.
    base.encryption.passphrase = "安全的备份口令！"
    assert.deepEqual(validateBackupSettingsForm(base), [])

    // Clearing the configured passphrase blocks full sync again.
    base.encryption.hasPassphrase = true
    base.encryption.passphrase = ""
    base.encryption.clearPassphrase = true
    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "full_sync_requires_encryption",
      ),
    )
  })

  it("validates retention, WebDAV URLs, and S3 required fields", () => {
    const webdavDraft = backupSettingsToDraft(makeSettingsResponse())
    webdavDraft.remote.enabled = true
    webdavDraft.remote.provider = "webdav"
    webdavDraft.remote.retention = 101
    webdavDraft.remote.webdav.url = "http://user:pass@dav.local/path"
    const webdavIssues = validateBackupSettingsForm(webdavDraft)
    assert.ok(webdavIssues.includes("retention_out_of_range"))
    assert.ok(webdavIssues.includes("webdav_url_credentials"))

    webdavDraft.remote.retention = 5
    webdavDraft.remote.webdav.url = "http://dav.local/path"
    assert.deepEqual(validateBackupSettingsForm(webdavDraft), [
      "webdav_url_insecure_http",
    ])
    webdavDraft.remote.webdav.allowInsecureHttp = true
    assert.deepEqual(validateBackupSettingsForm(webdavDraft), [])

    const s3Draft = backupSettingsToDraft(makeSettingsResponse())
    s3Draft.remote.enabled = true
    s3Draft.remote.provider = "s3"
    s3Draft.remote.s3.endpoint = "http://minio.local:9000"
    const s3Issues = validateBackupSettingsForm(s3Draft)
    assert.ok(s3Issues.includes("s3_bucket_required"))
    assert.ok(s3Issues.includes("s3_access_key_required"))
    assert.ok(s3Issues.includes("s3_secret_key_required"))
    assert.ok(s3Issues.includes("s3_endpoint_insecure_http"))

    s3Draft.remote.s3.bucket = "bkt"
    s3Draft.remote.s3.accessKeyId = "ak"
    s3Draft.remote.s3.hasSecretAccessKey = true
    s3Draft.remote.s3.allowInsecureHttp = true
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [])

    s3Draft.remote.s3.clearSecretAccessKey = true
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [
      "s3_secret_key_required",
    ])
  })

  it("omits blank secrets and keeps clear_* mutually exclusive with new secret values", () => {
    const draft = backupSettingsToDraft(
      makeSettingsResponse({
        encryption: { enabled: true, kdf: "argon2id", has_passphrase: true },
        remote: {
          enabled: true,
          provider: "webdav",
          sync_memory: true,
          sync_full: false,
          retention: 3,
          auto_sync: true,
          webdav: {
            url: " https://dav.example.com ",
            username: " bob ",
            prefix: " pref ",
            allow_insecure_http: false,
            allow_private_network: true,
            has_password: true,
          },
          s3: {
            endpoint: " https://s3.example.com ",
            region: " auto ",
            bucket: " bkt ",
            prefix: " p ",
            access_key_id: " AK ",
            use_path_style: true,
            allow_insecure_http: false,
            allow_private_network: false,
            has_secret_access_key: true,
          },
        },
      }),
    )

    const preserved = buildBackupSettingsPayload(draft)
    assert.equal("passphrase" in (preserved.encryption ?? {}), false)
    assert.equal("clear_passphrase" in (preserved.encryption ?? {}), false)
    assert.equal("password" in (preserved.remote?.webdav ?? {}), false)
    assert.equal("clear_password" in (preserved.remote?.webdav ?? {}), false)
    assert.equal("secret_access_key" in (preserved.remote?.s3 ?? {}), false)
    assert.equal(
      "clear_secret_access_key" in (preserved.remote?.s3 ?? {}),
      false,
    )
    assert.equal(preserved.remote?.webdav.url, "https://dav.example.com")

    draft.encryption.passphrase = "new-passphrase"
    draft.encryption.clearPassphrase = true
    draft.remote.webdav.password = "new-webdav-pass"
    draft.remote.s3.secretAccessKey = "new-s3-secret"
    draft.remote.s3.clearSecretAccessKey = true

    const cleared = buildBackupSettingsPayload(draft)
    assert.equal(cleared.encryption?.clear_passphrase, true)
    assert.equal("passphrase" in (cleared.encryption ?? {}), false)
    assert.equal(cleared.remote?.webdav.password, "new-webdav-pass")
    assert.equal("clear_password" in (cleared.remote?.webdav ?? {}), false)
    assert.equal(cleared.remote?.s3.clear_secret_access_key, true)
    assert.equal("secret_access_key" in (cleared.remote?.s3 ?? {}), false)

    const remoteOnly = buildBackupRemotePayload(draft)
    assert.equal(remoteOnly.provider, "webdav")
    assert.equal(remoteOnly.s3.clear_secret_access_key, true)
  })

  it("formats archive sizes cleanly", () => {
    assert.equal(formatBackupSize(0), "0 KB")
    assert.equal(formatBackupSize(512), "1 KB")
    assert.equal(formatBackupSize(2048), "2 KB")
    assert.equal(formatBackupSize(2 * 1024 * 1024), "2.0 MB")
  })
})

describe("backupApi and encrypted backup memoryApi wiring", () => {
  type RecordedRequest = {
    url: string
    init?: RequestInit
  }
  const originalFetch = globalThis.fetch
  let requests: RecordedRequest[]

  beforeEach(() => {
    requests = []
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      requests.push({ url: String(input), init })
      return new Response("{}", { status: 200 })
    }
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it("calls all /api/backup/* endpoints with expected methods and payloads", async () => {
    const draft = backupSettingsToDraft(makeSettingsResponse())
    draft.remote.provider = "webdav"
    draft.remote.webdav.url = "https://dav.example.com"

    await backupApi.getSettings()
    await backupApi.updateSettings(buildBackupSettingsPayload(draft))
    await backupApi.testRemote(buildBackupRemotePayload(draft))
    await backupApi.listRemote()
    await backupApi.syncRemote()
    await backupApi.pullRemote("memory-backup-1.tar.gz.enc")

    assert.equal(requests[0].url, "/api/backup/settings")
    assert.equal(requests[1].url, "/api/backup/settings")
    assert.equal(requests[1].init?.method, "PUT")
    assert.equal(requests[2].url, "/api/backup/remote/test")
    assert.equal(requests[2].init?.method, "POST")
    assert.equal(
      JSON.parse(String(requests[2].init?.body)).remote.provider,
      "webdav",
    )
    assert.equal(requests[3].url, "/api/backup/remote/list")
    assert.equal(requests[4].url, "/api/backup/remote/sync")
    assert.equal(requests[4].init?.method, "POST")
    assert.equal(requests[5].url, "/api/backup/remote/pull")
    assert.deepEqual(JSON.parse(String(requests[5].init?.body)), {
      name: "memory-backup-1.tar.gz.enc",
    })
  })

  it("passes optional passphrase on restoreBackup and uploadBackup only when non-empty", async () => {
    await memoryApi.restoreBackup("a.tar.gz", false, "memory", "   ")
    await memoryApi.restoreBackup("b.tar.gz.enc", true, "full", "my-secret")

    const bodyA = JSON.parse(String(requests[0].init?.body)) as Record<
      string,
      unknown
    >
    const bodyB = JSON.parse(String(requests[1].init?.body)) as Record<
      string,
      unknown
    >
    assert.equal("passphrase" in bodyA, false)
    assert.equal(bodyB.passphrase, "my-secret")
    assert.equal(bodyB.scope, "full")

    const file = new File(["enc"], "b.tar.gz.enc", {
      type: "application/octet-stream",
    })
    await memoryApi.uploadBackup(file, "full", "upload-secret")
    const form = requests[2].init?.body as FormData
    assert.equal(requests[2].url, "/api/memory/backups/upload?scope=full")
    assert.equal(form.get("passphrase"), "upload-secret")
    assert.equal(form.get("scope"), "full")

    await memoryApi.uploadBackup(file, "memory", "   ")
    const emptyForm = requests[3].init?.body as FormData
    assert.equal(emptyForm.has("passphrase"), false)
  })
})
