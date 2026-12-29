export class AuthRequestError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfterSeconds: number | null;

  constructor(
    status: number,
    code: string,
    retryAfterSeconds: number | null = null,
  ) {
    super(`Authentication request failed (${status}): ${code}`);
    this.name = 'AuthRequestError';
    this.status = status;
    this.code = code;
    this.retryAfterSeconds = retryAfterSeconds;
  }
}
