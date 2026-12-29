import type {
  BackupProvider,
  BackupRemoteUpdatePayload,
  BackupS3UpdatePayload,
  BackupSettingsResponse,
  BackupSettingsUpdatePayload,
  BackupWebDAVUpdatePayload,
} from "@/api/backup"

export const DEFAULT_BACKUP_KDF = "argon2id"
export const DEFAULT_BACKUP_REMOTE_RETENTION = 5
export const MIN_BACKUP_PASSPHRASE_LEN = 8
export const MAX_BACKUP_REMOTE_RETENTION = 100

export interface BackupSettingsFormDraft {
  encryption: {
    enabled: boolean
    kdf: string
    hasPassphrase: boolean
    passphrase: string
    clearPassphrase: boolean
  }
  remote: {
    enabled: boolean
    provider: BackupProvider
    syncMemory: boolean
    syncFull: boolean
    retention: number
    autoSync: boolean
    webdav: {
      url: string
      username: string
      password: string
      clearPassword: boolean
      prefix: string
      allowInsecureHttp: boolean
      allowPrivateNetwork: boolean
      hasPassword: boolean
    }
    s3: {
      endpoint: string
      region: string
      bucket: string
      prefix: string
      accessKeyId: string
      secretAccessKey: string
      clearSecretAccessKey: boolean
      usePathStyle: boolean
      allowInsecureHttp: boolean
      allowPrivateNetwork: boolean
      hasSecretAccessKey: boolean
    }
  }
}

export type BackupValidationCode =
  | "kdf_unsupported"
  | "encryption_passphrase_required"
  | "encryption_passphrase_too_short"
  | "retention_out_of_range"
  | "full_sync_requires_encryption"
  | "provider_required"
  | "webdav_url_required"
  | "webdav_url_invalid"
  | "webdav_url_credentials"
  | "webdav_url_insecure_http"
  | "s3_bucket_required"
  | "s3_access_key_required"
  | "s3_secret_key_required"
  | "s3_endpoint_invalid"
  | "s3_endpoint_credentials"
  | "s3_endpoint_insecure_http"

export function isEncryptedBackupName(name: string): boolean {
  return name.trim().toLowerCase().endsWith(".tar.gz.enc")
}

export function normalizeBackupProvider(raw: string): BackupProvider {
  const value = raw.trim().toLowerCase()
  if (value === "webdav" || value === "s3") {
    return value
  }
  return ""
}

export function backupSettingsToDraft(
  res: BackupSettingsResponse,
): BackupSettingsFormDraft {
  const retention = res.remote.retention
  return {
    encryption: {
      enabled: res.encryption.enabled,
      kdf: res.encryption.kdf?.trim().toLowerCase() || DEFAULT_BACKUP_KDF,
      hasPassphrase: res.encryption.has_passphrase,
      passphrase: "",
      clearPassphrase: false,
    },
    remote: {
      enabled: res.remote.enabled,
      provider: normalizeBackupProvider(res.remote.provider),
      syncMemory: res.remote.sync_memory,
      syncFull: res.remote.sync_full,
      retention:
        Number.isInteger(retention) &&
        retention >= 1 &&
        retention <= MAX_BACKUP_REMOTE_RETENTION
          ? retention
          : DEFAULT_BACKUP_REMOTE_RETENTION,
      autoSync: res.remote.auto_sync,
      webdav: {
        url: res.remote.webdav.url ?? "",
        username: res.remote.webdav.username ?? "",
        password: "",
        clearPassword: false,
        prefix: res.remote.webdav.prefix ?? "",
        allowInsecureHttp: res.remote.webdav.allow_insecure_http,
        allowPrivateNetwork: res.remote.webdav.allow_private_network,
        hasPassword: res.remote.webdav.has_password,
      },
      s3: {
        endpoint: res.remote.s3.endpoint ?? "",
        region: res.remote.s3.region ?? "",
        bucket: res.remote.s3.bucket ?? "",
        prefix: res.remote.s3.prefix ?? "",
        accessKeyId: res.remote.s3.access_key_id ?? "",
        secretAccessKey: "",
        clearSecretAccessKey: false,
        usePathStyle: res.remote.s3.use_path_style,
        allowInsecureHttp: res.remote.s3.allow_insecure_http,
        allowPrivateNetwork: res.remote.s3.allow_private_network,
        hasSecretAccessKey: res.remote.s3.has_secret_access_key,
      },
    },
  }
}

export function hasEffectivePassphrase(
  draft: BackupSettingsFormDraft,
): boolean {
  if (draft.encryption.clearPassphrase) {
    return false
  }
  return (
    draft.encryption.passphrase.trim().length > 0 ||
    draft.encryption.hasPassphrase
  )
}

export function fullSyncBlockedByEncryption(
  draft: BackupSettingsFormDraft,
): boolean {
  return (
    draft.remote.enabled &&
    draft.remote.syncFull &&
    (!draft.encryption.enabled || !hasEffectivePassphrase(draft))
  )
}

function validateRemoteUrl(
  raw: string,
  required: boolean,
  allowInsecureHttp: boolean,
  codes: {
    required?: BackupValidationCode
    invalid: BackupValidationCode
    credentials: BackupValidationCode
    insecure: BackupValidationCode
  },
): BackupValidationCode | null {
  const trimmed = raw.trim()
  if (!trimmed) {
    return required ? (codes.required ?? codes.invalid) : null
  }
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    return codes.invalid
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return codes.invalid
  }
  if (!parsed.hostname) {
    return codes.invalid
  }
  if (parsed.username || parsed.password) {
    return codes.credentials
  }
  if (parsed.protocol === "http:" && !allowInsecureHttp) {
    return codes.insecure
  }
  return null
}

function codePointLength(value: string): number {
  return Array.from(value).length
}

export function validateBackupSettingsForm(
  draft: BackupSettingsFormDraft,
): BackupValidationCode[] {
  const issues: BackupValidationCode[] = []

  const kdf = draft.encryption.kdf.trim().toLowerCase()
  if (kdf !== "" && kdf !== DEFAULT_BACKUP_KDF) {
    issues.push("kdf_unsupported")
  }

  const trimmedPassphrase = draft.encryption.passphrase.trim()
  if (draft.encryption.enabled) {
    if (!draft.encryption.clearPassphrase && trimmedPassphrase.length > 0) {
      if (codePointLength(trimmedPassphrase) < MIN_BACKUP_PASSPHRASE_LEN) {
        issues.push("encryption_passphrase_too_short")
      }
    } else if (!hasEffectivePassphrase(draft)) {
      issues.push("encryption_passphrase_required")
    }
  } else if (
    !draft.encryption.clearPassphrase &&
    trimmedPassphrase.length > 0 &&
    codePointLength(trimmedPassphrase) < MIN_BACKUP_PASSPHRASE_LEN
  ) {
    issues.push("encryption_passphrase_too_short")
  }

  if (
    !Number.isInteger(draft.remote.retention) ||
    draft.remote.retention < 1 ||
    draft.remote.retention > MAX_BACKUP_REMOTE_RETENTION
  ) {
    issues.push("retention_out_of_range")
  }

  if (!draft.remote.enabled) {
    return issues
  }

  if (fullSyncBlockedByEncryption(draft)) {
    issues.push("full_sync_requires_encryption")
  }

  const provider = normalizeBackupProvider(draft.remote.provider)
  if (provider === "webdav") {
    const urlIssue = validateRemoteUrl(
      draft.remote.webdav.url,
      true,
      draft.remote.webdav.allowInsecureHttp,
      {
        required: "webdav_url_required",
        invalid: "webdav_url_invalid",
        credentials: "webdav_url_credentials",
        insecure: "webdav_url_insecure_http",
      },
    )
    if (urlIssue) {
      issues.push(urlIssue)
    }
  } else if (provider === "s3") {
    if (!draft.remote.s3.bucket.trim()) {
      issues.push("s3_bucket_required")
    }
    if (!draft.remote.s3.accessKeyId.trim()) {
      issues.push("s3_access_key_required")
    }
    const hasSecret =
      !draft.remote.s3.clearSecretAccessKey &&
      (draft.remote.s3.secretAccessKey.trim().length > 0 ||
        draft.remote.s3.hasSecretAccessKey)
    if (!hasSecret) {
      issues.push("s3_secret_key_required")
    }
    const endpointIssue = validateRemoteUrl(
      draft.remote.s3.endpoint,
      false,
      draft.remote.s3.allowInsecureHttp,
      {
        invalid: "s3_endpoint_invalid",
        credentials: "s3_endpoint_credentials",
        insecure: "s3_endpoint_insecure_http",
      },
    )
    if (endpointIssue) {
      issues.push(endpointIssue)
    }
  } else {
    issues.push("provider_required")
  }

  return issues
}

export function buildBackupRemotePayload(
  draft: BackupSettingsFormDraft,
): BackupRemoteUpdatePayload {
  const webdavPassword = draft.remote.webdav.password
  const webdav: BackupWebDAVUpdatePayload = {
    url: draft.remote.webdav.url.trim(),
    username: draft.remote.webdav.username.trim(),
    prefix: draft.remote.webdav.prefix.trim(),
    allow_insecure_http: draft.remote.webdav.allowInsecureHttp,
    allow_private_network: draft.remote.webdav.allowPrivateNetwork,
  }
  if (draft.remote.webdav.clearPassword) {
    webdav.clear_password = true
  } else if (webdavPassword.trim().length > 0) {
    webdav.password = webdavPassword
  }

  const s3Secret = draft.remote.s3.secretAccessKey
  const s3: BackupS3UpdatePayload = {
    endpoint: draft.remote.s3.endpoint.trim(),
    region: draft.remote.s3.region.trim(),
    bucket: draft.remote.s3.bucket.trim(),
    prefix: draft.remote.s3.prefix.trim(),
    access_key_id: draft.remote.s3.accessKeyId.trim(),
    use_path_style: draft.remote.s3.usePathStyle,
    allow_insecure_http: draft.remote.s3.allowInsecureHttp,
    allow_private_network: draft.remote.s3.allowPrivateNetwork,
  }
  if (draft.remote.s3.clearSecretAccessKey) {
    s3.clear_secret_access_key = true
  } else if (s3Secret.trim().length > 0) {
    s3.secret_access_key = s3Secret
  }

  return {
    enabled: draft.remote.enabled,
    provider: normalizeBackupProvider(draft.remote.provider),
    sync_memory: draft.remote.syncMemory,
    sync_full: draft.remote.syncFull,
    retention: draft.remote.retention,
    auto_sync: draft.remote.autoSync,
    webdav,
    s3,
  }
}

export function buildBackupSettingsPayload(
  draft: BackupSettingsFormDraft,
): BackupSettingsUpdatePayload {
  const passphrase = draft.encryption.passphrase.trim()
  const encryption: NonNullable<BackupSettingsUpdatePayload["encryption"]> = {
    enabled: draft.encryption.enabled,
    kdf: draft.encryption.kdf.trim().toLowerCase() || DEFAULT_BACKUP_KDF,
  }
  if (draft.encryption.clearPassphrase) {
    encryption.clear_passphrase = true
  } else if (passphrase.length > 0) {
    encryption.passphrase = passphrase
  }

  return {
    encryption,
    remote: buildBackupRemotePayload(draft),
  }
}

export function formatBackupSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return "0 KB"
  }
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  }
  return `${Math.max(1, Math.round(bytes / 1024))} KB`
}
