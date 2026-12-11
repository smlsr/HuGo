import { fieldLook } from '@hos/ui/admin';
import { cn } from '@hos/platform/utils/cn';
import { useForm, useStore } from '@tanstack/react-form';
import { useMutation } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { useId, useRef, useState, type ReactNode } from 'react';
import { z } from 'zod';
import { TOAST_MS, useAdminApp } from '@/app/app';
import { Icon } from '@/app/icons';
import { isAdminProblem } from '@/lib/http';
import { ChangePassword } from './change-password';
import { FIRST_SIGN_IN_HREF, loginCopy as t, loginErrorCopy } from './copy';
import type { LoginSearch } from './search';
import { clearSsoError, followSsoRedirect, signIn, ssoError, startSso } from './sign-in';

export interface LoginValues {
  identifier: string;
  password: string;
  sso: boolean;
  tenant: string;
}

const loginForm = z
  .object({ identifier: z.string().trim().min(1, t.identifierRequired), password: z.string(), sso: z.boolean(), tenant: z.string() })
  .superRefine((v, ctx) => {
    if (!v.sso && !v.password) ctx.addIssue({ code: 'custom', path: ['password'], message: t.passwordRequired });
  });

// GET /v1/admin/_data/status (adminDataStatus): the settings page reads it under this key.
export const dataStatusKey = ['admin', 'data-status'] as const;

const labelLook = 'mb-[5px] block text-[12px] font-bold text-adm-slate';
const inputLook = cn(fieldLook, 'w-full px-3 py-2.5 text-adm-base placeholder:text-[#757575]');

function errorText(errors: readonly unknown[]): string | undefined {
  for (const e of errors) {
    if (typeof e === 'string' && e) return e;
    if (e && typeof e === 'object' && 'message' in e && typeof e.message === 'string') return e.message;
  }
  return undefined;
}

function Spinner(): ReactNode {
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" className="size-4 animate-spin" fill="none" stroke="currentColor" strokeWidth={3}>
      <circle cx="12" cy="12" r="9" className="opacity-25" />
      <path d="M21 12a9 9 0 0 0-9-9" strokeLinecap="round" />
    </svg>
  );
}

export interface LoginPageProps {
  search: LoginSearch;
}

// LOGIN (/login; admin-hub.html #view-login): identifier + password, the "Sign in with SSO" checkbox that collapses
// the password, errors under the button and the First sign-in hint. The page is the same in every mode (LOGIN.md §3).
// ?tenant= pre-selects a platform admin's customer.
export function LoginPage({ search }: LoginPageProps): ReactNode {
  const app = useAdminApp();
  const navigate = useNavigate();
  const ids = useId();
  const busy = useRef(false);
  const [showPassword, setShowPassword] = useState(false);
  const [mustChange, setMustChange] = useState<{ identifier: string; current: string } | null>(null);

  const login = useMutation({
    mutationFn: (v: LoginValues) => signIn(app, v, { tenant: v.tenant || undefined }),
    meta: { inlineErrors: true },
    onSuccess: () => navigate({ href: search.return_to ?? '/', replace: true }),
  });
  const ssoStart = useMutation({
    mutationFn: (identifier: string) => startSso(app, identifier, search.return_to),
    meta: { inlineErrors: true },
  });

  const form = useForm({
    defaultValues: {
      identifier: '',
      password: '',
      sso: false,
      tenant: search.tenant ?? '',
    } satisfies LoginValues as LoginValues,
    validators: { onSubmit: loginForm },
    onSubmit: async ({ value }) => {
      if (busy.current) return;
      busy.current = true;
      try {
        if (value.sso) {
          const start = await ssoStart.mutateAsync(value.identifier.trim());
          // The redirect is the server's. A live IdP URL leaves this page without a session.
          // return_to and tenant stay with the round trip; /sso/callback is only where the code is exchanged.
          followSsoRedirect(
            start.redirect,
            (href) => {
              void navigate({ href, replace: true });
            },
            { returnTo: search.return_to, tenant: value.tenant.trim() || undefined },
          );
          return;
        }
        await login.mutateAsync(value);
      } catch (e) {
        if (!value.sso && isAdminProblem(e) && e.code === 'password_change_required') {
          setMustChange({ identifier: value.identifier.trim(), current: value.password });
          login.reset();
        }
        // login.error / ssoStart.error renders the alert.
      } finally {
        busy.current = false;
      }
    },
  });
  const sso = useStore(form.store, (s) => s.values.sso);
  const submitting = useStore(form.store, (s) => s.isSubmitting) || login.isPending || ssoStart.isPending;

  const failure = login.error ?? ssoStart.error ?? ssoError(app);
  const alert = failure ? loginErrorCopy(failure) : null;

  const submit = () => {
    if (busy.current || submitting) return;
    clearSsoError(app);
    login.reset();
    ssoStart.reset();
    void form.handleSubmit();
  };

  return (
    <div
      id="view-login"
      data-screen="LOGIN"
      data-hos-app="admin"
      className="flex min-h-screen w-full flex-col items-center justify-center overflow-x-hidden bg-adm-cream px-4 py-6 font-adm leading-[normal] text-adm-ink"
    >
      <main className="w-full max-w-[440px] rounded-adm-card border border-adm-line bg-adm-card p-7 max-[480px]:p-5">
        <div className="mb-[18px] flex items-center gap-2">
          <span aria-hidden="true" className="inline-flex size-[34px] flex-none items-center justify-center rounded-adm-field bg-adm-kale text-adm-card">
            <Icon name="shield" size={19} strokeWidth={2.6} />
          </span>
          <div>
            <div className="text-adm-lg leading-none font-extrabold">{t.wordmark}</div>
            <div className="mt-[3px] text-adm-xs text-adm-slate">{t.wordmarkSub}</div>
          </div>
        </div>
        {mustChange ? (
          <ChangePassword
            app={app}
            identifier={mustChange.identifier}
            current={mustChange.current}
            tenant={form.getFieldValue('tenant').trim() || undefined}
            onCancel={() => setMustChange(null)}
            onDone={() => navigate({ href: search.return_to ?? '/', replace: true })}
          />
        ) : (
          <>
        <h1 className="text-[24px] font-extrabold">{t.title}</h1>
        <p className="mt-1 mb-4 text-[13px] text-adm-slate">{t.intro}</p>

        <form
          noValidate
          aria-label={t.title}
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation();
            submit();
          }}
        >
          <form.Field name="identifier">
            {(field) => {
              const error = errorText(field.state.meta.errors);
              return (
                <div className="mb-3">
                  <label htmlFor={`${ids}-identifier`} className={labelLook}>
                    {t.identifier}
                  </label>
                  <input
                    id={`${ids}-identifier`}
                    name="identifier"
                    type="text"
                    autoFocus
                    autoComplete="username"
                    autoCapitalize="none"
                    spellCheck={false}
                    value={field.state.value}
                    onChange={(e) => field.handleChange(e.target.value)}
                    onBlur={field.handleBlur}
                    aria-invalid={error ? true : undefined}
                    aria-describedby={error ? `${ids}-identifier-error` : undefined}
                    className={cn(inputLook, error && 'border-adm-poor')}
                  />
                  {error ? (
                    <div id={`${ids}-identifier-error`} className="mt-1 text-[11.5px] font-semibold text-adm-poor">
                      {error}
                    </div>
                  ) : null}
                </div>
              );
            }}
          </form.Field>

          <div
            id="loginPwField"
            data-collapsed={sso}
            aria-hidden={sso ? true : undefined}
            inert={sso}
            className={cn('grid transition-[grid-template-rows,opacity] duration-200 ease-out', sso ? 'grid-rows-[0fr] opacity-0' : 'grid-rows-[1fr] opacity-100')}
          >
            <div className="min-h-0 overflow-hidden">
              <form.Field name="password">
                {(field) => {
                  const error = sso ? undefined : errorText(field.state.meta.errors);
                  return (
                    <div className="mb-3">
                      <label htmlFor={`${ids}-password`} className={labelLook}>
                        {t.password}
                      </label>
                      <div className="flex items-center gap-2">
                        <input
                          id={`${ids}-password`}
                          name="password"
                          type={showPassword ? 'text' : 'password'}
                          autoComplete="current-password"
                          disabled={sso}
                          tabIndex={sso ? -1 : undefined}
                          value={field.state.value}
                          onChange={(e) => field.handleChange(e.target.value)}
                          onBlur={field.handleBlur}
                          aria-invalid={error ? true : undefined}
                          aria-describedby={error ? `${ids}-password-error` : undefined}
                          className={cn(inputLook, 'min-w-0 flex-1', error && 'border-adm-poor')}
                        />
                        <button
                          type="button"
                          disabled={sso}
                          tabIndex={sso ? -1 : undefined}
                          aria-label={t.showPassword}
                          aria-pressed={showPassword}
                          onClick={() => setShowPassword((v) => !v)}
                          className="inline-flex size-[34px] flex-none items-center justify-center rounded-adm-field border border-adm-line text-adm-slate"
                        >
                          <Icon name="eye" size={15} />
                        </button>
                      </div>
                      {error ? (
                        <div id={`${ids}-password-error`} className="mt-1 text-[11.5px] font-semibold text-adm-poor">
                          {error}
                        </div>
                      ) : null}
                    </div>
                  );
                }}
              </form.Field>
            </div>
          </div>

          <form.Field name="sso">
            {(field) => (
              <div id="loginSsoRow">
                <div className="flex items-center gap-2">
                  <input
                    id={`${ids}-sso`}
                    type="checkbox"
                    checked={field.state.value}
                    onChange={(e) => {
                      field.handleChange(e.target.checked);
                      login.reset();
                      ssoStart.reset();
                      clearSsoError(app);
                    }}
                    aria-describedby={`${ids}-sso-hint`}
                    className="m-0 size-[13px] flex-none"
                  />
                  <label htmlFor={`${ids}-sso`} className="min-w-0 flex-1 text-[13px] font-bold">
                    {t.sso}
                  </label>
                </div>
                <div id={`${ids}-sso-hint`} className="mt-0.5 mr-0 mb-3.5 ml-6 text-[12px] text-adm-slate">
                  {t.ssoHint}
                  {field.state.value ? ` ${t.ssoHintChecked}` : null}
                </div>
              </div>
            )}
          </form.Field>

          <button
            type="submit"
            id="loginBtn"
            disabled={submitting}
            aria-busy={submitting || undefined}
            className="mt-1 inline-flex w-full items-center justify-center gap-2 rounded-adm-pill bg-adm-kale p-3 text-[14px] font-bold text-adm-card disabled:cursor-default disabled:opacity-60"
          >
            {submitting ? <Spinner /> : null}
            {sso ? t.submitSso : t.submit}
          </button>
          <span role="status" className="sr-only">
            {submitting ? t.submitting : ''}
          </span>
          {alert ? (
            <div role="alert" className="mt-3 flex items-center gap-2 text-[12.5px] font-semibold text-adm-poor">
              <Icon name="alert" size={14} className="mt-px flex-none" />
              <span>{alert}</span>
            </div>
          ) : null}
          <p id="loginFirstSignIn" className="mt-3 text-center text-[12px]">
            <a href={FIRST_SIGN_IN_HREF} target="_blank" rel="noreferrer" className="font-bold text-adm-kale-dark underline-offset-2 hover:underline">
              {t.firstSignIn}
            </a>
          </p>
        </form>

        <div className="mt-3.5 text-center text-[11.5px] text-adm-slate">
          <Icon name="lock" size={11} className="inline align-[-2px]" /> {t.audited}
          {' · '}
          <button
            type="button"
            className="text-[13.3333px] font-bold text-adm-kale-dark"
            onClick={() => app.toaster.notify({ title: t.forgotToast, tone: 'info', timeout: TOAST_MS })}
          >
            {t.forgot}
          </button>
        </div>
          </>
        )}
      </main>

      <footer className="mt-[18px] text-[11.5px] text-adm-slate">{t.footer}</footer>
    </div>
  );
}
