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
  | "remote_sync_requires_encryption"
  | "full_sync_requires_encryption"
  | "provider_required"
  | "webdav_url_required"
  | "webdav_url_invalid"
  | "webdav_url_credentials"
  | "webdav_url_insecure_http"
  | "webdav_url_http_requires_private"
  | "webdav_url_http_public_ip"
  | "s3_bucket_required"
  | "s3_access_key_required"
  | "s3_secret_key_required"
  | "s3_endpoint_invalid"
  | "s3_endpoint_credentials"
  | "s3_endpoint_insecure_http"
  | "s3_endpoint_http_requires_private"
  | "s3_endpoint_http_public_ip"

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

/**
 * Returns true when remote sync (memory or full) is enabled without backup
 * encryption and an effective passphrase.
 */
export function remoteSyncBlockedByEncryption(
  draft: BackupSettingsFormDraft,
): boolean {
  return (
    draft.remote.enabled &&
    (draft.remote.syncMemory || draft.remote.syncFull) &&
    (!draft.encryption.enabled || !hasEffectivePassphrase(draft))
  )
}

/**
 * Compatibility wrapper for callers checking only full-backup remote sync.
 */
export function fullSyncBlockedByEncryption(
  draft: BackupSettingsFormDraft,
): boolean {
  return (
    draft.remote.enabled &&
    draft.remote.syncFull &&
    (!draft.encryption.enabled || !hasEffectivePassphrase(draft))
  )
}

function parseIPv4Octets(raw: string): number[] | null {
  const parts = raw.split(".")
  if (parts.length !== 4) {
    return null
  }
  const octets: number[] = []
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) {
      return null
    }
    const value = Number(part)
    if (!Number.isInteger(value) || value < 0 || value > 255) {
      return null
    }
    octets.push(value)
  }
  return octets
}

function isPrivateOrRestrictedIPv4Octets(octets: number[]): boolean {
  const [a, b] = octets
  if (a === 0 || a === 10 || a === 127) {
    return true
  }
  if (a === 100 && b >= 64 && b <= 127) {
    return true
  }
  if (a === 169 && b === 254) {
    return true
  }
  if (a === 172 && b >= 16 && b <= 31) {
    return true
  }
  if (a === 192 && b === 168) {
    return true
  }
  return false
}

function parseIPv6Hextets(raw: string): number[] | null {
  let addr = raw
  if (addr.startsWith("[") && addr.endsWith("]")) {
    addr = addr.slice(1, -1)
  }
  const zoneIdx = addr.indexOf("%")
  if (zoneIdx >= 0) {
    addr = addr.slice(0, zoneIdx)
  }
  if (!addr.includes(":")) {
    return null
  }

  // Handle trailing dotted-quad IPv4 suffix (e.g. ::ffff:192.168.1.1).
  const lastColon = addr.lastIndexOf(":")
  const tail = addr.slice(lastColon + 1)
  let embeddedIPv4Hextets: number[] | null = null
  if (tail.includes(".")) {
    const octets = parseIPv4Octets(tail)
    if (!octets) {
      return null
    }
    embeddedIPv4Hextets = [
      (octets[0] << 8) | octets[1],
      (octets[2] << 8) | octets[3],
    ]
    addr = addr.slice(0, lastColon + 1)
    if (addr.endsWith(":") && !addr.endsWith("::")) {
      addr = addr.slice(0, -1)
    }
  }

  const doubleColonParts = addr.split("::")
  if (doubleColonParts.length > 2) {
    return null
  }

  const parseGroups = (segment: string): number[] | null => {
    if (!segment) {
      return []
    }
    const groups = segment.split(":")
    const values: number[] = []
    for (const group of groups) {
      if (!/^[0-9a-fA-F]{1,4}$/.test(group)) {
        return null
      }
      values.push(parseInt(group, 16))
    }
    return values
  }

  const left = parseGroups(doubleColonParts[0])
  if (!left) {
    return null
  }
  const right =
    doubleColonParts.length === 2 ? parseGroups(doubleColonParts[1]) : []
  if (!right) {
    return null
  }
  const suffixLen = embeddedIPv4Hextets ? embeddedIPv4Hextets.length : 0
  const totalFixed = left.length + right.length + suffixLen
  if (doubleColonParts.length === 1) {
    if (totalFixed !== 8) {
      return null
    }
    return [...left, ...(embeddedIPv4Hextets ?? [])]
  }
  if (totalFixed > 7) {
    return null
  }
  const zeros = new Array<number>(8 - totalFixed).fill(0)
  return [...left, ...zeros, ...right, ...(embeddedIPv4Hextets ?? [])]
}

function classifyLiteralIP(hostname: string): "private" | "public" | null {
  const trimmed = hostname.trim()
  if (!trimmed) {
    return null
  }
  const ipv4 = parseIPv4Octets(trimmed)
  if (ipv4) {
    return isPrivateOrRestrictedIPv4Octets(ipv4) ? "private" : "public"
  }
  const ipv6 = parseIPv6Hextets(trimmed)
  if (!ipv6) {
    return null
  }
  const isAllZeroPrefix =
    ipv6[0] === 0 &&
    ipv6[1] === 0 &&
    ipv6[2] === 0 &&
    ipv6[3] === 0 &&
    ipv6[4] === 0
  // :: (unspecified) and ::1 (loopback)
  if (isAllZeroPrefix && ipv6[5] === 0 && ipv6[6] === 0 && ipv6[7] <= 1) {
    return "private"
  }
  // ::ffff:0:0/96 (IPv4-mapped IPv6)
  if (isAllZeroPrefix && ipv6[5] === 0xffff) {
    const mapped = [
      (ipv6[6] >> 8) & 0xff,
      ipv6[6] & 0xff,
      (ipv6[7] >> 8) & 0xff,
      ipv6[7] & 0xff,
    ]
    return isPrivateOrRestrictedIPv4Octets(mapped) ? "private" : "public"
  }
  // fc00::/7 (unique local address)
  if ((ipv6[0] & 0xfe00) === 0xfc00) {
    return "private"
  }
  // fe80::/10 (link-local address)
  if ((ipv6[0] & 0xffc0) === 0xfe80) {
    return "private"
  }
  return "public"
}

/**
 * Returns true when hostname is a literal private, loopback, link-local,
 * unspecified, CGNAT (100.64.0.0/10), IPv6 ULA (fc00::/7), ::1, or fe80::/10
 * address (supports bracketed IPv6 such as "[::1]").
 */
export function isPrivateOrRestrictedIP(hostname: string): boolean {
  return classifyLiteralIP(hostname) === "private"
}

function validateRemoteUrl(
  raw: string,
  required: boolean,
  allowInsecureHttp: boolean,
  allowPrivateNetwork: boolean,
  codes: {
    required?: BackupValidationCode
    invalid: BackupValidationCode
    credentials: BackupValidationCode
    insecure: BackupValidationCode
    httpRequiresPrivate: BackupValidationCode
    httpPublicIp: BackupValidationCode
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
  if (parsed.protocol === "http:") {
    if (!allowInsecureHttp) {
      return codes.insecure
    }
    if (!allowPrivateNetwork) {
      return codes.httpRequiresPrivate
    }
    if (classifyLiteralIP(parsed.hostname) === "public") {
      return codes.httpPublicIp
    }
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

  if (remoteSyncBlockedByEncryption(draft)) {
    issues.push("remote_sync_requires_encryption")
  }

  const provider = normalizeBackupProvider(draft.remote.provider)
  if (provider === "webdav") {
    const urlIssue = validateRemoteUrl(
      draft.remote.webdav.url,
      true,
      draft.remote.webdav.allowInsecureHttp,
      draft.remote.webdav.allowPrivateNetwork,
      {
        required: "webdav_url_required",
        invalid: "webdav_url_invalid",
        credentials: "webdav_url_credentials",
        insecure: "webdav_url_insecure_http",
        httpRequiresPrivate: "webdav_url_http_requires_private",
        httpPublicIp: "webdav_url_http_public_ip",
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
      draft.remote.s3.allowPrivateNetwork,
      {
        invalid: "s3_endpoint_invalid",
        credentials: "s3_endpoint_credentials",
        insecure: "s3_endpoint_insecure_http",
        httpRequiresPrivate: "s3_endpoint_http_requires_private",
        httpPublicIp: "s3_endpoint_http_public_ip",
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
