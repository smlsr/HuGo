import { useCallback, useEffect, useRef, useState } from 'react';
import type { components } from '@hugo/api-client-ts';

export type ApiProblem = components['schemas']['Problem'];

export interface ActionResponseLike {
  status?: number;
  response?: { status?: number };
  error?: Partial<ApiProblem> | { message?: string; status?: number } | string;
}

export type CardActionResult = void | ActionResponseLike;

export interface CardErrorInfo {
  status?: number;
  message: string;
}

function getNumericStatus(obj: Record<string, unknown>): number | undefined {
  if (typeof obj.status === 'number') return obj.status;
  if (typeof obj.statusCode === 'number') return obj.statusCode;
  const response = obj.response;
  if (response !== null && typeof response === 'object' && !Array.isArray(response)) {
    const respStatus = (response as Record<string, unknown>).status;
    if (typeof respStatus === 'number') return respStatus;
  }
  const error = obj.error;
  if (error !== null && typeof error === 'object' && !Array.isArray(error)) {
    const errStatus = (error as Record<string, unknown>).status;
    if (typeof errStatus === 'number') return errStatus;
  }
  return undefined;
}

function extractMessageFromObject(obj: Record<string, unknown>): string | undefined {
  for (const key of ['detail', 'title', 'message'] as const) {
    const val = obj[key];
    if (typeof val === 'string' && val.trim() !== '') {
      return val.trim();
    }
  }
  return undefined;
}

export function extractActionErrorFromResult(result: unknown): CardErrorInfo | null {
  if (result === null || result === undefined || typeof result !== 'object') {
    return null;
  }
  const record = result as Record<string, unknown>;
  const status = getNumericStatus(record);
  const rawErr = record.error;

  if (rawErr === undefined && (status === undefined || status < 400)) {
    return null;
  }

  let message: string | undefined;
  if (typeof rawErr === 'string' && rawErr.trim() !== '') {
    message = rawErr.trim();
  } else if (rawErr !== null && typeof rawErr === 'object' && !Array.isArray(rawErr)) {
    message = extractMessageFromObject(rawErr as Record<string, unknown>);
  }
  if (message === undefined) {
    message = extractMessageFromObject(record);
  }
  if (message === undefined) {
    message = status === 403 ? 'Forbidden: you do not have permission for this action.' : `Action failed (HTTP ${status ?? 'error'}).`;
  }
  return { status, message };
}

export function extractActionErrorFromThrown(err: unknown): CardErrorInfo {
  if (err instanceof Error) {
    const record = err as unknown as Record<string, unknown>;
    const status = getNumericStatus(record);
    const detail = extractMessageFromObject(record);
    const message =
      detail ??
      (err.message.trim() !== ''
        ? err.message.trim()
        : status === 403
          ? 'Forbidden: you do not have permission for this action.'
          : 'Action failed.');
    return { status, message };
  }
  if (err !== null && typeof err === 'object' && !Array.isArray(err)) {
    const record = err as Record<string, unknown>;
    const status = getNumericStatus(record);
    const extracted = extractActionErrorFromResult(record);
    if (extracted !== null) {
      return extracted;
    }
    return {
      status,
      message:
        extractMessageFromObject(record) ??
        (status === 403
          ? 'Forbidden: you do not have permission for this action.'
          : 'Action failed.'),
    };
  }
  return {
    message: typeof err === 'string' && err.trim() !== '' ? err.trim() : 'Action failed.',
  };
}

export function useCardAction<TOutcome extends string>() {
  const [submitting, setSubmitting] = useState(false);
  const [outcome, setOutcome] = useState<TOutcome | null>(null);
  const [error, setError] = useState<CardErrorInfo | null>(null);
  const inFlightRef = useRef(false);
  const resolvedRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const run = useCallback(
    async (nextOutcome: TOutcome, fn: () => CardActionResult | Promise<CardActionResult>) => {
      if (inFlightRef.current || resolvedRef.current) {
        return false;
      }
      inFlightRef.current = true;
      setSubmitting(true);
      setError(null);
      try {
        const result = await fn();
        const resultError = extractActionErrorFromResult(result);
        if (resultError !== null) {
          if (mountedRef.current) {
            setError(resultError);
            setSubmitting(false);
          }
          inFlightRef.current = false;
          return false;
        }
        resolvedRef.current = true;
        if (mountedRef.current) {
          setOutcome(nextOutcome);
          setSubmitting(false);
        }
        inFlightRef.current = false;
        return true;
      } catch (err: unknown) {
        const thrownError = extractActionErrorFromThrown(err);
        if (mountedRef.current) {
          setError(thrownError);
          setSubmitting(false);
        }
        inFlightRef.current = false;
        return false;
      }
    },
    [],
  );

  return {
    submitting,
    outcome,
    error,
    disabled: submitting || outcome !== null,
    run,
  };
}
