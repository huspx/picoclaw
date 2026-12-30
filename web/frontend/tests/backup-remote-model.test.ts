import assert from "node:assert/strict"
import { afterEach, beforeEach, describe, it } from "node:test"

import {
  type BackupRemoteSyncResponse,
  type BackupSettingsResponse,
  backupApi,
} from "@/api/backup"
import {
  DEFAULT_BACKUP_KDF,
  DEFAULT_BACKUP_REMOTE_RETENTION,
  backupSettingsToDraft,
  buildBackupRemotePayload,
  buildBackupSettingsPayload,
  formatBackupSize,
  fullSyncBlockedByEncryption,
  isEncryptedBackupName,
  isPrivateOrRestrictedIP,
  remoteSyncBlockedByEncryption,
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

  it("enforces unified encryption policy for memory and full remote sync", () => {
    const base = backupSettingsToDraft(makeSettingsResponse())
    base.remote.enabled = true
    base.remote.provider = "webdav"
    base.remote.webdav.url = "https://dav.example.com/backups"
    base.remote.syncMemory = true
    base.remote.syncFull = false

    assert.equal(fullSyncBlockedByEncryption(base), false)
    assert.equal(remoteSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "remote_sync_requires_encryption",
      ),
    )

    base.remote.syncMemory = false
    base.remote.syncFull = true
    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.equal(remoteSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "remote_sync_requires_encryption",
      ),
    )

    base.encryption.enabled = true
    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.equal(remoteSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "encryption_passphrase_required",
      ),
    )

    base.encryption.passphrase = "1234567"
    assert.equal(fullSyncBlockedByEncryption(base), false)
    assert.equal(remoteSyncBlockedByEncryption(base), false)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "encryption_passphrase_too_short",
      ),
    )

    // 8 Unicode code points pass length validation.
    base.encryption.passphrase = "安全的备份口令！"
    assert.deepEqual(validateBackupSettingsForm(base), [])

    // Clearing the configured passphrase blocks remote sync again.
    base.encryption.hasPassphrase = true
    base.encryption.passphrase = ""
    base.encryption.clearPassphrase = true
    assert.equal(fullSyncBlockedByEncryption(base), true)
    assert.equal(remoteSyncBlockedByEncryption(base), true)
    assert.ok(
      validateBackupSettingsForm(base).includes(
        "remote_sync_requires_encryption",
      ),
    )
  })

  it("classifies private/restricted vs public IP literals accurately", () => {
    assert.equal(isPrivateOrRestrictedIP("192.168.1.10"), true)
    assert.equal(isPrivateOrRestrictedIP("10.0.0.1"), true)
    assert.equal(isPrivateOrRestrictedIP("172.16.0.1"), true)
    assert.equal(isPrivateOrRestrictedIP("127.0.0.1"), true)
    assert.equal(isPrivateOrRestrictedIP("169.254.1.1"), true)
    assert.equal(isPrivateOrRestrictedIP("100.64.0.1"), true)
    assert.equal(isPrivateOrRestrictedIP("[::1]"), true)
    assert.equal(isPrivateOrRestrictedIP("::1"), true)
    assert.equal(isPrivateOrRestrictedIP("[fc00::1]"), true)
    assert.equal(isPrivateOrRestrictedIP("[fd12:3456::1]"), true)
    assert.equal(isPrivateOrRestrictedIP("[fe80::1]"), true)
    assert.equal(isPrivateOrRestrictedIP("[::ffff:192.168.1.1]"), true)

    assert.equal(isPrivateOrRestrictedIP("8.8.8.8"), false)
    assert.equal(isPrivateOrRestrictedIP("100.128.0.1"), false)
    assert.equal(isPrivateOrRestrictedIP("172.32.0.1"), false)
    assert.equal(isPrivateOrRestrictedIP("[2001:4860:4860::8888]"), false)
    assert.equal(isPrivateOrRestrictedIP("[::ffff:8.8.8.8]"), false)
    assert.equal(isPrivateOrRestrictedIP("nas.local"), false)
  })

  it("validates retention, WebDAV URLs, HTTP private-network lock, and S3 required fields", () => {
    const webdavDraft = backupSettingsToDraft(makeSettingsResponse())
    webdavDraft.encryption.enabled = true
    webdavDraft.encryption.hasPassphrase = true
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
    assert.deepEqual(validateBackupSettingsForm(webdavDraft), [
      "webdav_url_http_requires_private",
    ])
    webdavDraft.remote.webdav.allowPrivateNetwork = true
    assert.deepEqual(validateBackupSettingsForm(webdavDraft), [])

    for (const url of [
      "http://192.168.1.10/dav",
      "http://127.0.0.1:8080/dav",
      "http://100.64.0.1/dav",
      "http://[::1]:8080/dav",
    ]) {
      webdavDraft.remote.webdav.url = url
      assert.deepEqual(validateBackupSettingsForm(webdavDraft), [], url)
    }

    for (const url of [
      "http://8.8.8.8/dav",
      "http://100.128.0.1/dav",
      "http://[2001:4860:4860::8888]/dav",
      "http://[::ffff:8.8.8.8]/dav",
    ]) {
      webdavDraft.remote.webdav.url = url
      assert.deepEqual(
        validateBackupSettingsForm(webdavDraft),
        ["webdav_url_http_public_ip"],
        url,
      )
    }

    const s3Draft = backupSettingsToDraft(makeSettingsResponse())
    s3Draft.encryption.enabled = true
    s3Draft.encryption.hasPassphrase = true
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
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [
      "s3_endpoint_http_requires_private",
    ])

    s3Draft.remote.s3.allowPrivateNetwork = true
    s3Draft.remote.s3.endpoint = "http://192.168.1.10:9000"
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [])

    s3Draft.remote.s3.endpoint = "http://8.8.8.8:9000"
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [
      "s3_endpoint_http_public_ip",
    ])

    s3Draft.remote.s3.endpoint = "http://[2001:4860:4860::8888]:9000"
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [
      "s3_endpoint_http_public_ip",
    ])

    s3Draft.remote.s3.endpoint = "http://[::1]:9000"
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [])

    s3Draft.remote.s3.clearSecretAccessKey = true
    assert.deepEqual(validateBackupSettingsForm(s3Draft), [
      "s3_secret_key_required",
    ])
  })

  it("supports optional skipped_plaintext on sync state and sync response", () => {
    const settings = makeSettingsResponse({
      sync_state: {
        last_uploaded: [],
        synced_files: [],
        last_pruned: [],
        skipped_plaintext: ["memory-backup-legacy.tar.gz"],
      },
    })
    assert.deepEqual(settings.sync_state.skipped_plaintext, [
      "memory-backup-legacy.tar.gz",
    ])

    const response: BackupRemoteSyncResponse = {
      provider: "webdav",
      uploaded: ["memory-backup-20260101.tar.gz.enc"],
      skipped: [],
      skipped_plaintext: ["memory-backup-legacy.tar.gz"],
      pruned: [],
      state: settings.sync_state,
    }
    assert.deepEqual(response.skipped_plaintext, [
      "memory-backup-legacy.tar.gz",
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
