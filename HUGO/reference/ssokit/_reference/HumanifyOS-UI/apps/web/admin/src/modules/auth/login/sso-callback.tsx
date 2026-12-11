import { useNavigate } from '@tanstack/react-router';
import { useEffect, useState, type ReactNode } from 'react';
import { useAdminApp } from '@/app/app';
import { loginCopy } from './copy';
import { LoginPage } from './login-page';
import type { LoginSearch } from './search';
import { safeTenant, ssoLanding } from './search';
import { exchangeSsoCode, readSsoHandoff, type SsoRoundTrip } from './sign-in';

export interface SsoCallbackSearch {
  code: string;
  state: string;
  return_to?: string;
  tenant?: string;
}

export function validateSsoSearch(search: Record<string, unknown>): SsoCallbackSearch {
  const text = (v: unknown) => (typeof v === 'string' ? v : typeof v === 'number' ? String(v) : '');
  // Always set return_to. The router merges this over the raw query, so omitting the key would
  // leave a leaked `/sso/callback` in place and the session would open on the code route.
  const out: SsoCallbackSearch = {
    code: text(search.code),
    state: text(search.state),
    return_to: ssoLanding(text(search.return_to) || undefined),
  };
  const tenant = safeTenant(text(search.tenant) || undefined);
  if (tenant) out.tenant = tenant;
  return out;
}

function loginAgain(search: SsoCallbackSearch): LoginSearch {
  const again: LoginSearch = {};
  if (search.return_to && search.return_to !== '/') again.return_to = search.return_to;
  if (search.tenant) again.tenant = search.tenant;
  return again;
}

// The query wins when it names a page or a customer. A live IdP return carries only code and state, so the
// tab handoff supplies the rest. `/` is the default for a missing return path, not an explicit choice.
function callbackTrip(search: SsoCallbackSearch, handoff: SsoRoundTrip): { returnTo: string; tenant?: string } {
  const fromQuery = search.return_to && search.return_to !== '/' ? search.return_to : undefined;
  const returnTo = fromQuery ?? handoff.returnTo ?? search.return_to ?? '/';
  const tenant = safeTenant(search.tenant) ?? handoff.tenant;
  return tenant ? { returnTo, tenant } : { returnTo };
}

// /sso/callback?code=&state=&return_to=&tenant=: trade the IdP code for the platform bearer, then open
// return_to (or Admin home). /sso/callback itself is never that page. A refused state is the login page
// and its alert, with the same return path and tenant kept for another try. Nothing is stored.
export function SsoCallbackScreen({ search }: { search: SsoCallbackSearch }): ReactNode {
  const app = useAdminApp();
  const navigate = useNavigate();
  const { code, state } = search;
  const [trip] = useState(() => callbackTrip(search, readSsoHandoff(`${code}\u0000${state}`)));
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let live = true;
    void exchangeSsoCode(app, { code, state }, { tenant: trip.tenant }).then((ok) => {
      if (!live) return;
      if (ok) {
        void navigate({ href: ssoLanding(trip.returnTo), replace: true });
        return;
      }
      setFailed(true);
    });
    return () => {
      live = false;
    };
  }, [app, code, state, trip, navigate]);

  if (failed) return <LoginPage search={loginAgain({ ...search, return_to: trip.returnTo, tenant: trip.tenant })} />;
  return (
    <div className="flex min-h-screen items-center justify-center bg-adm-cream font-adm text-adm-ink">
      <p role="status" className="text-[14px] font-semibold text-adm-slate">
        {loginCopy.submitting}
      </p>
    </div>
  );
}
