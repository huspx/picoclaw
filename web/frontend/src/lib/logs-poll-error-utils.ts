export interface PollErrorState {
  message: string | null
  lastUpdatedAt: number
}

export const INITIAL_POLL_ERROR_STATE: PollErrorState = {
  message: null,
  lastUpdatedAt: 0,
}

export const POLL_ERROR_THROTTLE_MS = 10_000
const MAX_POLL_ERROR_LENGTH = 160

export function formatPollError(error: unknown): string {
  const raw =
    error instanceof Error
      ? error.message.trim() || error.name
      : typeof error === "string"
        ? error.trim()
        : error === null || error === undefined
          ? ""
          : String(error).trim()
  const message = raw === "" ? "Error" : raw
  return message.length > MAX_POLL_ERROR_LENGTH
    ? `${message.slice(0, MAX_POLL_ERROR_LENGTH - 1)}…`
    : message
}

export function transitionPollError(
  current: PollErrorState,
  nextError: string | null,
  now: number,
  throttleMs = POLL_ERROR_THROTTLE_MS,
): PollErrorState {
  if (nextError === null) {
    if (current.message === null) {
      return current
    }
    return { message: null, lastUpdatedAt: now }
  }

  if (nextError === current.message) {
    return current
  }

  if (
    current.message !== null &&
    current.lastUpdatedAt > 0 &&
    now - current.lastUpdatedAt < throttleMs
  ) {
    return current
  }

  return { message: nextError, lastUpdatedAt: now }
}
