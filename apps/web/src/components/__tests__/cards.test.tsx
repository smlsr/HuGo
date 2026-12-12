import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, test, vi } from 'vitest';
import type {
  ApprovalRequestedData,
  QuestionAskedData,
  SigninRequestedData,
  SkillProposedData,
} from '@hugo/api-client-ts';
import {
  ApprovalCard,
  DraftSkillCard,
  InstallCard,
  QuestionCard,
  SignInCard,
  type ApprovalAnswer,
  type InstallCardPlugin,
} from '../chat';

const sampleApproval: ApprovalRequestedData = {
  id: 'apr_01',
  kind: 'send',
  summary: 'Send quarterly export email to finance@acme.test',
  detail: { recipient: 'finance@acme.test', attachment: 'q4.csv' },
};

const sampleChoiceQuestion: QuestionAskedData = {
  id: 'q_01',
  kind: 'ask_user',
  prompt: 'Which region should I deploy to?',
  choices: ['us-east1', 'europe-west1'],
};

const sampleSecretQuestion: QuestionAskedData = {
  id: 'q_02',
  kind: 'request_secret',
  prompt: 'Provide the staging webhook signing secret.',
};

const sampleDraft: SkillProposedData = {
  id: 'sk_01',
  name: 'export-leads',
  revision: 1,
  digest: 'sha256:abc123',
  summary: 'Exports qualified CRM leads into CSV.',
};

const samplePlugin: InstallCardPlugin = {
  name: 'hugo/social-web',
  version: '1.2.0',
  digest: 'sha256:def456',
  publisher: 'HUGO',
  signature_ok: true,
  permissions: ['browser:linkedin.com', 'network:read'],
};

const sampleSignIn: SigninRequestedData = {
  request_id: 'si_01',
  site: 'linkedin.com',
  reason: 'Session expired during feed check',
};

describe('UIF-WEB-UI card actions', () => {
  test('UIF-WEB-UI AC1: every card button fires its callback once with the right answer', async () => {
    const user = userEvent.setup();

    // 1. ApprovalCard: all 4 answers + in-flight double-click guard
    const approvalCases: Array<{ testId: string; expected: ApprovalAnswer }> = [
      { testId: 'approval-allow-once', expected: 'allow_once' },
      { testId: 'approval-allow-conversation', expected: 'allow_conversation' },
      { testId: 'approval-allow-always', expected: 'allow_always' },
      { testId: 'approval-deny', expected: 'deny' },
    ];

    for (const { testId, expected } of approvalCases) {
      let resolvePending!: () => void;
      const onAnswer = vi.fn(
        () =>
          new Promise<void>((resolve) => {
            resolvePending = resolve;
          }),
      );
      const { unmount } = render(
        <ApprovalCard approval={sampleApproval} onAnswer={onAnswer} />,
      );

      const btn = screen.getByTestId(testId);
      await user.click(btn);
      await user.click(btn); // second click while in-flight must not fire again

      expect(onAnswer).toHaveBeenCalledTimes(1);
      expect(onAnswer).toHaveBeenCalledWith(expected);
      expect(btn).toBeDisabled();

      resolvePending();
      await waitFor(() => {
        if (expected === 'allow_conversation') {
          expect(screen.getByTestId('approval-grant-banner')).toBeInTheDocument();
        } else {
          expect(screen.getByRole('status')).toBeInTheDocument();
        }
      });
      unmount();
    }

    // 2. QuestionCard: choice click
    {
      const onAnswer = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <QuestionCard question={sampleChoiceQuestion} onAnswer={onAnswer} />,
      );
      await user.click(screen.getByTestId('question-choice-1'));
      expect(onAnswer).toHaveBeenCalledTimes(1);
      expect(onAnswer).toHaveBeenCalledWith({
        id: 'q_01',
        kind: 'ask_user',
        selected: 'europe-west1',
      });
      await waitFor(() => expect(screen.getByText('Answered')).toBeInTheDocument());
      unmount();
    }

    // 3. QuestionCard: secret input uses password field and submits once
    {
      const onAnswer = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <QuestionCard question={sampleSecretQuestion} onAnswer={onAnswer} />,
      );
      const input = screen.getByTestId('question-input');
      expect(input).toHaveAttribute('type', 'password');
      await user.type(input, 'top-secret-value');
      await user.click(screen.getByTestId('question-submit'));
      expect(onAnswer).toHaveBeenCalledTimes(1);
      expect(onAnswer).toHaveBeenCalledWith({
        id: 'q_02',
        kind: 'request_secret',
        selected: 'top-secret-value',
      });
      unmount();
    }

    // 4. DraftSkillCard: save and test callbacks
    {
      const onSave = vi.fn().mockResolvedValue(undefined);
      const onTest = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <DraftSkillCard draft={sampleDraft} onSave={onSave} onTest={onTest} />,
      );
      await user.click(screen.getByTestId('draft-save'));
      expect(onSave).toHaveBeenCalledTimes(1);
      expect(onSave).toHaveBeenCalledWith(sampleDraft);
      expect(onTest).not.toHaveBeenCalled();
      await waitFor(() => expect(screen.getByText('Skill saved')).toBeInTheDocument());
      unmount();
    }
    {
      const onSave = vi.fn().mockResolvedValue(undefined);
      const onTest = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <DraftSkillCard draft={sampleDraft} onSave={onSave} onTest={onTest} />,
      );
      await user.click(screen.getByTestId('draft-test'));
      expect(onTest).toHaveBeenCalledTimes(1);
      expect(onTest).toHaveBeenCalledWith(sampleDraft);
      await waitFor(() => expect(screen.getByText('Test run started')).toBeInTheDocument());
      unmount();
    }

    // 5. InstallCard: consent and decline callbacks
    {
      const onConsent = vi.fn().mockResolvedValue(undefined);
      const onDecline = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <InstallCard plugin={samplePlugin} onConsent={onConsent} onDecline={onDecline} />,
      );
      await user.click(screen.getByTestId('install-consent'));
      expect(onConsent).toHaveBeenCalledTimes(1);
      expect(onConsent).toHaveBeenCalledWith({
        name: 'hugo/social-web',
        version: '1.2.0',
        digest: 'sha256:def456',
        consent: true,
      });
      await waitFor(() => expect(screen.getByText('Installed')).toBeInTheDocument());
      unmount();
    }
    {
      const onConsent = vi.fn().mockResolvedValue(undefined);
      const onDecline = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <InstallCard plugin={samplePlugin} onConsent={onConsent} onDecline={onDecline} />,
      );
      await user.click(screen.getByTestId('install-decline'));
      expect(onDecline).toHaveBeenCalledTimes(1);
      expect(onDecline).toHaveBeenCalledWith({
        name: 'hugo/social-web',
        version: '1.2.0',
        digest: 'sha256:def456',
        consent: false,
      });
      await waitFor(() => expect(screen.getByText('Declined')).toBeInTheDocument());
      unmount();
    }

    // 6. SignInCard: takeover then finish callbacks
    {
      const onTakeOver = vi.fn().mockResolvedValue(undefined);
      const onFinish = vi.fn().mockResolvedValue(undefined);
      const { unmount } = render(
        <SignInCard request={sampleSignIn} onTakeOver={onTakeOver} onFinish={onFinish} />,
      );
      await user.click(screen.getByTestId('screen-takeover'));
      expect(onTakeOver).toHaveBeenCalledTimes(1);
      expect(onTakeOver).toHaveBeenCalledWith(sampleSignIn);
      await waitFor(() => expect(screen.getByText('You are in control')).toBeInTheDocument());

      await user.click(screen.getByTestId('signin-finish'));
      expect(onFinish).toHaveBeenCalledTimes(1);
      expect(onFinish).toHaveBeenCalledWith(sampleSignIn);
      await waitFor(() => expect(screen.getByText('Sign-in finished')).toBeInTheDocument());
      unmount();
    }
  });

  test('UIF-WEB-UI AC2: a 403 from any card action displays the error text and re-enables buttons', async () => {
    const user = userEvent.setup();

    // 1. ApprovalCard with openapi-fetch-style resolved 403 Problem
    {
      const onAnswer = vi
        .fn()
        .mockResolvedValueOnce({
          response: { status: 403 },
          error: {
            type: 'about:blank',
            title: 'Forbidden',
            status: 403,
            code: 'FORBIDDEN',
            detail: 'Role viewer cannot answer approvals.',
          },
        })
        .mockResolvedValueOnce(undefined);

      const { unmount } = render(
        <ApprovalCard approval={sampleApproval} onAnswer={onAnswer} />,
      );

      const allowBtn = screen.getByTestId('approval-allow-once');
      await user.click(allowBtn);

      await waitFor(() => {
        expect(screen.getByTestId('card-error')).toHaveTextContent(
          'Role viewer cannot answer approvals.',
        );
      });
      expect(allowBtn).not.toBeDisabled();
      expect(screen.getByTestId('approval-deny')).not.toBeDisabled();

      // Retry after 403 succeeds
      await user.click(allowBtn);
      expect(onAnswer).toHaveBeenCalledTimes(2);
      await waitFor(() => {
        expect(screen.queryByTestId('card-error')).not.toBeInTheDocument();
        expect(screen.getByText('Allowed once')).toBeInTheDocument();
      });
      unmount();
    }

    // 2. QuestionCard with rejected 403 error
    {
      const onAnswer = vi.fn().mockRejectedValueOnce({
        status: 403,
        detail: 'Permission denied for answering bot questions.',
      });
      const { unmount } = render(
        <QuestionCard question={sampleChoiceQuestion} onAnswer={onAnswer} />,
      );
      const choiceBtn = screen.getByTestId('question-choice-0');
      await user.click(choiceBtn);

      await waitFor(() => {
        expect(screen.getByTestId('card-error')).toHaveTextContent(
          'Permission denied for answering bot questions.',
        );
      });
      expect(choiceBtn).not.toBeDisabled();
      unmount();
    }

    // 3. DraftSkillCard with resolved 403 status
    {
      const onSave = vi.fn().mockResolvedValueOnce({
        status: 403,
        error: { detail: 'You lack skills:write permission.' },
      });
      const onTest = vi.fn();
      const { unmount } = render(
        <DraftSkillCard draft={sampleDraft} onSave={onSave} onTest={onTest} />,
      );
      const saveBtn = screen.getByTestId('draft-save');
      await user.click(saveBtn);

      await waitFor(() => {
        expect(screen.getByTestId('card-error')).toHaveTextContent(
          'You lack skills:write permission.',
        );
      });
      expect(saveBtn).not.toBeDisabled();
      expect(screen.getByTestId('draft-test')).not.toBeDisabled();
      unmount();
    }

    // 4. InstallCard with rejected 403 Error
    {
      const err403 = Object.assign(new Error('Org policy blocks unapproved plugins (403).'), {
        status: 403,
      });
      const onConsent = vi.fn().mockRejectedValueOnce(err403);
      const { unmount } = render(
        <InstallCard plugin={samplePlugin} onConsent={onConsent} />,
      );
      const installBtn = screen.getByTestId('install-consent');
      await user.click(installBtn);

      await waitFor(() => {
        expect(screen.getByTestId('card-error')).toHaveTextContent(
          'Org policy blocks unapproved plugins (403).',
        );
      });
      expect(installBtn).not.toBeDisabled();
      unmount();
    }

    // 5. SignInCard with resolved 403 on takeover
    {
      const onTakeOver = vi.fn().mockResolvedValueOnce({
        response: { status: 403 },
        error: { detail: 'Computer takeover requires computers:control.' },
      });
      const onFinish = vi.fn();
      const { unmount } = render(
        <SignInCard request={sampleSignIn} onTakeOver={onTakeOver} onFinish={onFinish} />,
      );
      const takeoverBtn = screen.getByTestId('screen-takeover');
      await user.click(takeoverBtn);

      await waitFor(() => {
        expect(screen.getByTestId('card-error')).toHaveTextContent(
          'Computer takeover requires computers:control.',
        );
      });
      expect(takeoverBtn).not.toBeDisabled();
      expect(screen.getByTestId('signin-finish')).not.toBeDisabled();
      unmount();
    }
  });
});
