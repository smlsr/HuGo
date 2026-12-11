import type { Me } from '@hos/contracts/app';
import { cn } from '@hos/platform/utils/cn';
import { useForm, useStore } from '@tanstack/react-form';
import { useNavigate } from '@tanstack/react-router';
import { useId, useRef, useState, useSyncExternalStore, type ReactNode } from 'react';
import { meQueryOptions } from '@/api/app-me';
import { useLogin, usePasswordChange, useSsoStart } from '@/api/app-auth';
import { useQualityApp } from '@/app/app';
import { LockIcon, ShieldIcon } from '@/app/icons';
import { landingFor } from '@/app/landing';
import { APP_NAME, FOOTER, TAGLINE } from '@/app/shell';
import { isAppProblem } from '@/lib/http';
import { NO_PAGE_FOR_ROLE } from '@/lib/problems';
import { signInWithStubToken } from '@/lib/session';
import { DevLoginBox, devLoginOf, PreviewHint } from './dev-login';
import { COPY, identifierError, loginBody, loginErrorOf, LoginValuesSchema, PASSWORD_MESSAGE, readSsoPref, writeSsoPref, type LoginError, type LoginValues } from './model';
import { followSsoRedirect } from './sso-nav';

export interface LoginSearch {
  // HOS-Admin's "Preview as ›" (`/login?as=<role key>`, Q-164/Q-197).
  as?: string;
}

export function validateLoginSearch(search: Record<string, unknown>): LoginSearch {
  return typeof search.as === 'string' && search.as ? { as: search.as } : {};
}

// LOGIN.md §3: the card stacks below 760 px. jsdom answers through window.matchMedia like a browser does.
const NARROW = '(max-width: 759px)';

function subscribeNarrow(onChange: () => void): () => void {
  if (typeof window === 'undefined' || !window.matchMedia) return () => {};
  const mq = window.matchMedia(NARROW);
  mq.addEventListener?.('change', onChange);
  return () => mq.removeEventListener?.('change', onChange);
}

const readNarrow = (): boolean => typeof window !== 'undefined' && !!window.matchMedia && window.matchMedia(NARROW).matches;

function useNarrow(): boolean {
  return useSyncExternalStore(subscribeNarrow, readNarrow, () => false);
}

const labelLook = 'mb-[5px] block text-[12px] font-bold tracking-[.04em]';
const inputLook =
  'w-full rounded-[12px] border bg-[var(--card)] px-3 py-2.5 text-[13.5px] text-[var(--ink)] outline-none focus:border-[var(--kale)] focus:shadow-[0_0_0_3px_rgba(91,70,201,.14)]';

function EyeIcon({ open }: { open: boolean }): ReactNode {
  return (
    <svg width={16} height={16} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2.2} strokeLinecap="round" strokeLinejoin="round" aria-hidden focusable="false">
      <path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12Z" />
      <circle cx="12" cy="12" r="3" />
      {open ? null : <path d="M4 4l16 16" />}
    </svg>
  );
}

function AdminHint({ error }: { error: LoginError }): ReactNode {
  return (
    <p id="loginAdminHint" className="mt-2 text-[12.5px]" style={{ color: 'var(--slate)' }}>
      {COPY.adminHint}
      {' \u00b7 '}
      {error.adminUrl ? (
        <a href={error.adminUrl} className="font-bold underline" style={{ color: 'var(--kale)' }}>
          {COPY.adminLink}
        </a>
      ) : (
        COPY.adminAsk
      )}
    </p>
  );
}

export interface LoginScreenProps {
  search: LoginSearch;
  // A failed SSO round-trip (`/sso/callback` renders this screen with it).
  initialError?: unknown;
}

// LOGIN (`/login`, LOGIN.md §3): the card on the cream page — logo, title, identifier, password with show/hide (hidden
// by the SSO tick), the kale pill, the error line, the audit/forgot footer — then the DEV box and the page footer.
export function LoginScreen({ search, initialError }: LoginScreenProps): ReactNode {
  const app = useQualityApp();
  const navigate = useNavigate();
  const ids = useId();
  const narrow = useNarrow();
  const identifierRef = useRef<HTMLInputElement>(null);
  const busy = useRef(false);
  const [showPassword, setShowPassword] = useState(false);
  const [forgotOpen, setForgotOpen] = useState(false);
  const [failure, setFailure] = useState<unknown>(initialError);
  const [mustChange, setMustChange] = useState<{ identifier: string; current: string } | null>(null);
  const [nextPassword, setNextPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [changeError, setChangeError] = useState<string | null>(null);
  const dev = devLoginOf(search.as);

  const login = useLogin();
  const passwordChange = usePasswordChange();
  const ssoStart = useSsoStart();

  const land = (me: Me) => navigate({ to: landingFor(me.persona), replace: true } as never);

  const fail = (e: unknown) => {
    const err = loginErrorOf(e);
    // A /me without a Quality persona: the Q-00 toast, the bearer already dropped by startSession.
    if (err.admin) app.toasts.show(NO_PAGE_FOR_ROLE);
    setFailure(e);
  };

  const follow = (redirect: string) =>
    followSsoRedirect(redirect, (to, search) => {
      void navigate({ to, search, replace: true } as never);
    });

  const run = async (task: () => Promise<void>) => {
    if (busy.current) return;
    busy.current = true;
    setFailure(undefined);
    try {
      await task();
    } catch (e) {
      fail(e);
    } finally {
      busy.current = false;
    }
  };

  const form = useForm({
    defaultValues: { identifier: '', password: '', sso: readSsoPref() } satisfies LoginValues as LoginValues,
    validators: { onSubmit: LoginValuesSchema },
    onSubmit: ({ value }) =>
      run(async () => {
        if (value.sso) {
          follow((await ssoStart.mutateAsync(value.identifier.trim())).redirect);
          return;
        }
        try {
          await land((await login.mutateAsync(loginBody(value))).me);
        } catch (e) {
          if (isAppProblem(e) && e.code === 'password_change_required') {
            setMustChange({ identifier: value.identifier.trim(), current: value.password });
            return;
          }
          throw e;
        }
      }),
  });

  const sso = useStore(form.store, (s) => s.values.sso);
  const valid = useStore(form.store, (s) => LoginValuesSchema.safeParse(s.values).success);
  const attempted = useStore(form.store, (s) => s.submissionAttempts > 0);
  const passwordTyped = useStore(form.store, (s) => s.values.password !== '');
  const pending = login.isPending || ssoStart.isPending;
  const error = failure === undefined ? null : loginErrorOf(failure);

  const submit = () => {
    if (busy.current || pending) return;
    void form.handleSubmit();
  };

  const signInWithToken = (name: string) =>
    run(async () => {
      const me = await signInWithStubToken(app.session, name, () => app.queryClient.fetchQuery(meQueryOptions(app.http)), { enabled: app.config.tokenStub });
      await land(me);
    });

  return (
    <div
      id="view-login"
      data-screen="LOGIN"
      data-hos-app="quality"
      data-layout={narrow ? 'stacked' : 'centred'}
      className="flex min-h-screen w-full flex-col items-center font-sans"
      style={{ background: 'var(--cream)', color: 'var(--ink)', padding: narrow ? '24px 16px' : '64px 24px 32px', boxSizing: 'border-box' }}
    >
      <main id="loginCard" className="border" style={{ width: '100%', maxWidth: narrow ? 'none' : 440, boxSizing: 'border-box', background: 'var(--card)', borderColor: 'var(--line)', borderRadius: 'var(--radius-card)', boxShadow: 'var(--shadow-card)', padding: narrow ? 20 : 28 }}>
        <div className="mb-[18px] flex items-center gap-2">
          <span id="loginLogo" aria-hidden="true" className="inline-flex size-[34px] flex-none items-center justify-center rounded-[12px]" style={{ background: 'var(--kale)' }}>
            <ShieldIcon size={19} color="#fff" strokeWidth={2.6} />
          </span>
          <div>
            <div className="text-[16px] leading-none font-extrabold">{APP_NAME}</div>
            <div className="mt-[3px] text-[11px] leading-none" style={{ color: 'var(--slate)' }}>
              {TAGLINE}
            </div>
          </div>
        </div>

        {mustChange ? null : (
          <>
            <h1 className="text-[26px] leading-tight font-extrabold">{COPY.title}</h1>
            <p className="mt-1 mb-4 text-[13px]" style={{ color: 'var(--slate)' }}>
              {COPY.helper}
            </p>
          </>
        )}

        {dev.previewRole ? <PreviewHint roleLabel={dev.previewRole} /> : null}

        {mustChange ? (
          <form
            noValidate
            aria-label={COPY.changeTitle}
            onSubmit={(e) => {
              e.preventDefault();
              void run(async () => {
                if (nextPassword.length < 12) {
                  setChangeError(COPY.passwordTooShort);
                  return;
                }
                if (nextPassword !== confirmPassword) {
                  setChangeError(COPY.passwordMismatch);
                  return;
                }
                setChangeError(null);
                await land(
                  (
                    await passwordChange.mutateAsync({
                      identifier: mustChange.identifier,
                      current_password: mustChange.current,
                      new_password: nextPassword,
                    })
                  ).me,
                );
              });
            }}
          >
            <h1 className="text-[26px] leading-tight font-extrabold">{COPY.changeTitle}</h1>
            <p className="mt-1 mb-4 text-[13px]" style={{ color: 'var(--slate)' }}>
              {COPY.changeIntro}
            </p>
            <div className="mb-3">
              <label htmlFor={`${ids}-new-password`} className={labelLook} style={{ color: 'var(--slate)' }}>
                {COPY.newPassword}
              </label>
              <input id={`${ids}-new-password`} name="new-password" type="password" autoFocus autoComplete="new-password" value={nextPassword} onChange={(e) => setNextPassword(e.target.value)} className={inputLook} />
            </div>
            <div className="mb-3">
              <label htmlFor={`${ids}-confirm-password`} className={labelLook} style={{ color: 'var(--slate)' }}>
                {COPY.confirmPassword}
              </label>
              <input id={`${ids}-confirm-password`} name="confirm-password" type="password" autoComplete="new-password" value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} className={inputLook} />
            </div>
            <button type="submit" disabled={passwordChange.isPending} className="mt-1 inline-flex w-full items-center justify-center rounded-full p-3 text-[14px] font-bold text-white disabled:opacity-60" style={{ background: 'var(--kale)' }}>
              {COPY.changeSubmit}
            </button>
            <button type="button" className="mt-3 w-full text-[13px] font-semibold underline" onClick={() => setMustChange(null)}>
              {COPY.backToSignIn}
            </button>
            {changeError ? (
              <div role="alert" className="mt-3 text-[13px] font-semibold" style={{ color: 'var(--poor)' }}>
                {changeError}
              </div>
            ) : null}
          </form>
        ) : null}
        {!mustChange ? (
        <form
          noValidate
          aria-label={COPY.title}
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation();
            submit();
          }}
        >
          <form.Field name="identifier">
            {(field) => {
              // Not on a bare blur: the line would push the SSO tick down between mousedown and mouseup and lose the click.
              const shown = field.state.meta.isDirty || passwordTyped || attempted;
              const message = shown ? identifierError(field.state.value) : undefined;
              return (
                <div className="mb-3">
                  <label htmlFor={`${ids}-identifier`} className={labelLook} style={{ color: 'var(--slate)' }}>
                    {COPY.identifierLabel}
                  </label>
                  <input
                    ref={identifierRef}
                    id={`${ids}-identifier`}
                    name="identifier"
                    type="text"
                    autoFocus
                    autoComplete="username"
                    autoCapitalize="none"
                    spellCheck={false}
                    value={field.state.value}
                    onChange={(e) => {
                      setFailure(undefined);
                      field.handleChange(e.target.value);
                    }}
                    onBlur={field.handleBlur}
                    aria-invalid={message ? true : undefined}
                    aria-describedby={message ? `${ids}-identifier-error` : undefined}
                    className={inputLook}
                    style={{ borderColor: message ? 'var(--poor)' : 'var(--line)' }}
                  />
                  {message ? (
                    <div id={`${ids}-identifier-error`} className="mt-1 text-[11.5px] font-semibold" style={{ color: 'var(--poor)' }}>
                      {message}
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
            className="grid"
            style={{ gridTemplateRows: sso ? '0fr' : '1fr', opacity: sso ? 0 : 1, transition: 'grid-template-rows 200ms ease-out, opacity 200ms ease-out' }}
          >
            <div className="min-h-0 overflow-hidden">
              <form.Field name="password">
                {(field) => {
                  const shown = !sso && (field.state.meta.isDirty || attempted);
                  const message = shown && !field.state.value ? PASSWORD_MESSAGE : undefined;
                  return (
                    <div className="mb-3">
                      <label htmlFor={`${ids}-password`} className={labelLook} style={{ color: 'var(--slate)' }}>
                        {COPY.passwordLabel}
                      </label>
                      <div className="flex items-center gap-2">
                        <input
                          id={`${ids}-password`}
                          name="password"
                          type={showPassword ? 'text' : 'password'}
                          autoComplete="current-password"
                          disabled={sso}
                          value={field.state.value}
                          onChange={(e) => {
                            setFailure(undefined);
                            field.handleChange(e.target.value);
                          }}
                          onBlur={field.handleBlur}
                          aria-invalid={message ? true : undefined}
                          aria-describedby={message ? `${ids}-password-error` : undefined}
                          className={cn(inputLook, 'min-w-0 flex-1')}
                          style={{ borderColor: message ? 'var(--poor)' : 'var(--line)' }}
                        />
                        <button
                          type="button"
                          disabled={sso}
                          aria-label={showPassword ? COPY.hidePassword : COPY.showPassword}
                          aria-pressed={showPassword}
                          onClick={() => setShowPassword((v) => !v)}
                          className="inline-flex size-[40px] flex-none items-center justify-center rounded-[12px] border"
                          style={{ borderColor: 'var(--line)', color: 'var(--slate)' }}
                        >
                          <EyeIcon open={!showPassword} />
                        </button>
                      </div>
                      {message ? (
                        <div id={`${ids}-password-error`} className="mt-1 text-[11.5px] font-semibold" style={{ color: 'var(--poor)' }}>
                          {message}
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
              <div className="mb-4">
                <label htmlFor={`${ids}-sso`} className="inline-flex cursor-pointer items-center gap-2 text-[13px] font-semibold">
                  <input
                    id={`${ids}-sso`}
                    name="sso"
                    type="checkbox"
                    checked={field.state.value}
                    onChange={(e) => {
                      writeSsoPref(e.target.checked);
                      setFailure(undefined);
                      field.handleChange(e.target.checked);
                    }}
                    className="size-4"
                    style={{ accentColor: 'var(--kale)' }}
                  />
                  {COPY.sso}
                </label>
                {field.state.value ? (
                  <div id="loginSsoHelper" className="mt-0.5 ml-6 text-[12px]" style={{ color: 'var(--slate)' }}>
                    {COPY.ssoHelper}
                  </div>
                ) : null}
              </div>
            )}
          </form.Field>

          <button
            id="loginSubmit"
            type="submit"
            disabled={!valid || pending}
            aria-busy={pending || undefined}
            className="inline-flex h-[44px] w-full items-center justify-center rounded-full text-[14px] font-bold text-white transition-opacity disabled:cursor-not-allowed disabled:opacity-55"
            style={{ background: 'var(--kale)', borderRadius: 'var(--radius-pill)' }}
          >
            {sso ? COPY.submitSso : COPY.submit}
          </button>
        </form>
        ) : null}

        {error ? (
          <div id="loginError" role="alert" className="mt-3 flex items-start gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--poor)' }}>
            <span aria-hidden="true">{'\u26a0'}</span>
            <span>{error.message}</span>
          </div>
        ) : null}
        {error?.admin ? <AdminHint error={error} /> : null}

        <div id="loginFoot" className="mt-4 flex flex-wrap items-center gap-1 text-[11.5px]" style={{ color: 'var(--slate)' }}>
          <LockIcon size={12} color="currentColor" />
          <span>{COPY.audited}</span>
          <span aria-hidden="true">{'\u00b7'}</span>
          <button type="button" aria-expanded={forgotOpen} aria-controls="loginForgotNote" onClick={() => setForgotOpen((o) => !o)} className="font-semibold underline">
            {COPY.forgot}
          </button>
        </div>
        {forgotOpen ? (
          <p id="loginForgotNote" role="note" className="mt-2 rounded-[12px] px-3 py-2 text-[12px]" style={{ background: 'var(--cream)', color: 'var(--slate)' }}>
            {COPY.forgotNote}
          </p>
        ) : null}
      </main>

      <div className="w-full" style={{ maxWidth: narrow ? 'none' : 560 }}>
        <DevLoginBox tokenStub={app.config.tokenStub} disabled={pending} onToken={(name) => void signInWithToken(name)} />
      </div>

      <footer id="loginFooter" className="mt-6 text-center text-[11.5px]" style={{ color: 'var(--slate)' }}>
        {FOOTER}
      </footer>
    </div>
  );
}
