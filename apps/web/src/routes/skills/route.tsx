import { useEffect, useMemo, useState, type ChangeEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  TeamPolicyBanner,
  TeamSharedSkillsSection,
  useCurrentWorkspaceCapabilities,
} from '../team-permissions/MemberGovernanceWidgets';
import {
  isSkillOfflineError,
  useApproveSkillScriptMutation,
  useAttachBotSkillMutation,
  useBotSkillsQuery,
  useCreateSkillMutation,
  useDeleteSkillFileMutation,
  useDeleteSkillMutation,
  useDetachBotSkillMutation,
  useImportSkillMutation,
  usePutSkillFileMutation,
  useRevokeSkillScriptApprovalMutation,
  useRollbackSkillMutation,
  useSkillBotsQuery,
  useSkillFileContentQuery,
  useSkillFilesQuery,
  useSkillQuery,
  useSkillRevisionsQuery,
  useSkillsQuery,
  type SkillFile,
  type SkillImportResponse,
} from './queries';

type SkillSourceFilter = 'all' | 'authored' | 'taught' | 'saved_by_bot' | 'plugin' | 'builtin';

type BundleSection = 'root' | 'scripts' | 'references' | 'assets';

const SOURCE_FILTERS: readonly { value: SkillSourceFilter; label: string }[] = [
  { value: 'all', label: 'All sources' },
  { value: 'authored', label: 'Authored' },
  { value: 'taught', label: 'Taught' },
  { value: 'saved_by_bot', label: 'Saved by bot' },
  { value: 'plugin', label: 'Plugin' },
  { value: 'builtin', label: 'Built-in' },
] as const;

const DEFAULT_SKILL_MD = `---
name: weekly-summary
description: Summarize weekly pipeline metrics for the team.
---

# Weekly Summary

1. Read open pipeline deals.
2. Summarize blockers and wins.
`;

function classifyBundleSection(path: string | undefined): BundleSection {
  const p = (path ?? '').trim();
  if (p.startsWith('scripts/')) return 'scripts';
  if (p.startsWith('references/')) return 'references';
  if (p.startsWith('assets/')) return 'assets';
  return 'root';
}

function isExecutableScriptPath(path: string | undefined): boolean {
  if (!path) return false;
  return path.startsWith('scripts/') && (path.endsWith('.py') || path.endsWith('.sh'));
}

function detectScriptRuntime(path: string): 'python3' | 'bash' {
  return path.endsWith('.sh') ? 'bash' : 'python3';
}

function shortDigest(sha: string | undefined): string {
  if (!sha) return '—';
  return sha.length > 12 ? `${sha.slice(0, 12)}…` : sha;
}

function encodeBase64(bytes: Uint8Array): string {
  let binary = '';
  for (let i = 0; i < bytes.length; i += 1) {
    binary += String.fromCharCode(bytes[i]!);
  }
  return typeof btoa === 'function' ? btoa(binary) : '';
}

export function SkillsRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canWrite = hasPermission('skill', 'write');
  const canAdmin = hasPermission('skill', 'admin');
  const capabilities = useCurrentWorkspaceCapabilities();
  const personalSkillsAllowed = capabilities ? capabilities.allow_personal_skills : true;

  const [sourceFilter, setSourceFilter] = useState<SkillSourceFilter>('all');
  const [selectedSkillId, setSelectedSkillId] = useState<string>('');
  const [selectedFilePath, setSelectedFilePath] = useState<string>('SKILL.md');

  // Create/Edit SKILL.md editor state
  const [editorMode, setEditorMode] = useState<'none' | 'create' | 'edit'>('none');
  const [editorBotId, setEditorBotId] = useState<string>('');
  const [editorSkillMd, setEditorSkillMd] = useState<string>(DEFAULT_SKILL_MD);
  const [editorSeededKey, setEditorSeededKey] = useState<string>('');

  // Import panel state
  const [importOpen, setImportOpen] = useState<boolean>(false);
  const [importUrl, setImportUrl] = useState<string>('https://github.com/acme/hugo-skills');
  const [importSubpath, setImportSubpath] = useState<string>('skills/triage');
  const [importPreview, setImportPreview] = useState<SkillImportResponse | null>(null);

  // Multi-file bundle add/edit state (CR-003)
  const [newFilePath, setNewFilePath] = useState<string>('scripts/summarize.py');
  const [newFileContent, setNewFileContent] = useState<string>(
    "#!/usr/bin/env python3\nprint('summary ok')\n",
  );
  const [newFileEncoding, setNewFileEncoding] = useState<'utf8' | 'base64'>('utf8');
  const [inlineFileDraft, setInlineFileDraft] = useState<string>('');

  // Per-bot attachment selection (CR-003)
  const [attachBotId, setAttachBotId] = useState<string>('');

  // Rollback target selection
  const [rollbackRevision, setRollbackRevision] = useState<number | ''>('');

  // Feedback state
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const botsQuery = useSkillBotsQuery();
  const skillsQuery = useSkillsQuery(sourceFilter);

  const bots = botsQuery.data ?? [];
  const skills = skillsQuery.data ?? [];

  const defaultBotId = useMemo(() => {
    const atlas = bots.find((b) => b.name?.toLowerCase() === 'atlas');
    return atlas?.id ?? bots[0]?.id ?? '';
  }, [bots]);

  const effectiveSkillId = useMemo(() => {
    if (selectedSkillId && skills.some((s) => s.id === selectedSkillId)) {
      return selectedSkillId;
    }
    return skills[0]?.id ?? '';
  }, [selectedSkillId, skills]);

  const skillDetailQuery = useSkillQuery(effectiveSkillId || undefined);
  const revisionsQuery = useSkillRevisionsQuery(effectiveSkillId || undefined);
  const filesQuery = useSkillFilesQuery(effectiveSkillId || undefined);

  const activeSkill =
    skillDetailQuery.data ?? skills.find((s) => s.id === effectiveSkillId) ?? null;
  const revisions = revisionsQuery.data ?? [];
  const files = filesQuery.data ?? [];

  const effectiveFilePath = useMemo(() => {
    if (selectedFilePath && files.some((f) => f.path === selectedFilePath)) {
      return selectedFilePath;
    }
    return files[0]?.path ?? 'SKILL.md';
  }, [selectedFilePath, files]);

  const fileContentQuery = useSkillFileContentQuery(
    effectiveSkillId || undefined,
    files.length > 0 ? effectiveFilePath : undefined,
  );

  // Explicit SKILL.md fetch when editing SKILL.md while another bundle file is selected.
  const editSkillMdQuery = useSkillFileContentQuery(
    editorMode === 'edit' && effectiveSkillId ? effectiveSkillId : undefined,
    editorMode === 'edit' ? 'SKILL.md' : undefined,
  );

  const isBinaryInlineFile = fileContentQuery.data?.encoding === 'base64';
  const isInlineFileReady =
    !fileContentQuery.isPending &&
    !fileContentQuery.isLoading &&
    !fileContentQuery.isError &&
    fileContentQuery.data?.path === effectiveFilePath;

  useEffect(() => {
    if (fileContentQuery.data?.path === effectiveFilePath && fileContentQuery.data.content !== undefined) {
      setInlineFileDraft(fileContentQuery.data.content);
    } else {
      setInlineFileDraft('');
    }
  }, [fileContentQuery.data?.content, fileContentQuery.data?.path, effectiveFilePath]);

  useEffect(() => {
    if (editorMode !== 'edit' || !effectiveSkillId) return;
    const seedKey = `${effectiveSkillId}:${activeSkill?.revision ?? ''}`;
    if (
      editorSeededKey !== seedKey &&
      editSkillMdQuery.data?.path === 'SKILL.md' &&
      editSkillMdQuery.data.content !== undefined
    ) {
      setEditorSkillMd(editSkillMdQuery.data.content);
      setEditorSeededKey(seedKey);
    }
  }, [
    editorMode,
    effectiveSkillId,
    activeSkill?.revision,
    editorSeededKey,
    editSkillMdQuery.data?.path,
    editSkillMdQuery.data?.content,
  ]);

  const defaultAttachBotId = useMemo(() => {
    if (activeSkill?.bot_id) {
      const nonOwner = bots.find((b) => b.id && b.id !== activeSkill.bot_id);
      if (nonOwner?.id) return nonOwner.id;
    }
    return defaultBotId;
  }, [activeSkill?.bot_id, bots, defaultBotId]);

  const effectiveAttachBotId = attachBotId || defaultAttachBotId;
  const botSkillsQuery = useBotSkillsQuery(
    effectiveAttachBotId || undefined,
    activeSkill?.name || undefined,
  );
  const isOwnerBot = Boolean(
    activeSkill?.bot_id && effectiveAttachBotId && activeSkill.bot_id === effectiveAttachBotId,
  );
  const isAttachedToSelectedBot = useMemo(() => {
    if (!effectiveSkillId || !effectiveAttachBotId) return false;
    if (isOwnerBot) return true;
    return (botSkillsQuery.data ?? []).some((s) => s.id === effectiveSkillId);
  }, [isOwnerBot, botSkillsQuery.data, effectiveSkillId, effectiveAttachBotId]);

  const groupedFiles = useMemo(() => {
    const groups: Record<BundleSection, SkillFile[]> = {
      root: [],
      scripts: [],
      references: [],
      assets: [],
    };
    for (const file of files) {
      groups[classifyBundleSection(file.path)].push(file);
    }
    return groups;
  }, [files]);

  const activeFileMeta = useMemo(
    () => files.find((f) => f.path === effectiveFilePath) ?? null,
    [files, effectiveFilePath],
  );

  const priorRevisions = useMemo(
    () =>
      revisions.filter(
        (rev) => rev.revision !== undefined && rev.revision !== activeSkill?.revision,
      ),
    [revisions, activeSkill?.revision],
  );

  const effectiveRollbackRev = useMemo(() => {
    if (
      rollbackRevision !== '' &&
      priorRevisions.some((r) => r.revision === rollbackRevision)
    ) {
      return rollbackRevision;
    }
    return priorRevisions[0]?.revision ?? '';
  }, [rollbackRevision, priorRevisions]);

  const createMutation = useCreateSkillMutation();
  const deleteSkillMutation = useDeleteSkillMutation();
  const rollbackMutation = useRollbackSkillMutation();
  const importMutation = useImportSkillMutation();
  const putFileMutation = usePutSkillFileMutation();
  const deleteFileMutation = useDeleteSkillFileMutation();
  const approveScriptMutation = useApproveSkillScriptMutation();
  const revokeScriptMutation = useRevokeSkillScriptApprovalMutation();
  const attachBotMutation = useAttachBotSkillMutation();
  const detachBotMutation = useDetachBotSkillMutation();

  const primaryError = skillsQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && skills.length === 0 && !skillsQuery.data) {
    screenState = 'offline';
  } else if (skillsQuery.isPending) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isSkillOfflineError(primaryError) || !online ? 'offline' : 'error';
  } else if (skills.length === 0) {
    screenState = 'empty';
  }

  const handleOpenNew = () => {
    setActionError(null);
    setActionNotice(null);
    setEditorMode('create');
    setEditorSeededKey('');
    setEditorBotId(defaultBotId);
    setEditorSkillMd(DEFAULT_SKILL_MD);
  };

  const handleOpenEdit = () => {
    if (!activeSkill) return;
    setActionError(null);
    setActionNotice(null);
    setEditorMode('edit');
    setEditorBotId(activeSkill.bot_id ?? defaultBotId);
    if (fileContentQuery.data?.path === 'SKILL.md' && fileContentQuery.data.content !== undefined) {
      setEditorSkillMd(fileContentQuery.data.content);
      setEditorSeededKey(`${activeSkill.id ?? ''}:${activeSkill.revision ?? ''}`);
    } else {
      setEditorSkillMd('');
      setEditorSeededKey('');
    }
  };

  const isEditSkillMdReady =
    editorMode !== 'edit' ||
    (!editSkillMdQuery.isPending &&
      !editSkillMdQuery.isLoading &&
      !editSkillMdQuery.isError &&
      editSkillMdQuery.data?.path === 'SKILL.md');

  const handleSaveSkill = async () => {
    setActionError(null);
    setActionNotice(null);
    if (!isEditSkillMdReady) {
      setActionError('Wait for SKILL.md to finish loading before saving.');
      return;
    }
    if (!editorSkillMd.trim()) {
      setActionError('SKILL.md content cannot be empty.');
      return;
    }

    try {
      if (editorMode === 'create') {
        const created = await createMutation.mutateAsync({
          bot_id: editorBotId || defaultBotId || undefined,
          source: 'authored',
          enabled: true,
          skill_md: editorSkillMd,
        });
        if (created.id) {
          setSelectedSkillId(created.id);
        }
        setEditorMode('none');
        setEditorSeededKey('');
        setActionNotice(
          `Created skill "${created.name ?? created.id}" at revision ${created.revision ?? 1}.`,
        );
      } else if (editorMode === 'edit' && activeSkill?.id) {
        const res = await putFileMutation.mutateAsync({
          skillId: activeSkill.id,
          body: {
            path: 'SKILL.md',
            content: editorSkillMd,
            encoding: 'utf8',
            executable: false,
            base_revision: activeSkill.revision,
          },
        });
        setEditorMode('none');
        setEditorSeededKey('');
        setActionNotice(
          `Saved "${res.skill?.name ?? activeSkill.name}" at revision ${res.revision ?? res.skill?.revision ?? (activeSkill.revision ?? 1) + 1}.`,
        );
      }
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save skill.');
    }
  };

  const handleRollback = async () => {
    if (!activeSkill?.id || effectiveRollbackRev === '') return;
    setActionError(null);
    setActionNotice(null);
    try {
      const rolled = await rollbackMutation.mutateAsync({
        skillId: activeSkill.id,
        body: {
          target_revision: Number(effectiveRollbackRev),
          base_revision: activeSkill.revision,
        },
      });
      setActionNotice(
        `Rolled back "${rolled.name ?? activeSkill.name}" to revision ${effectiveRollbackRev} (active rev ${rolled.revision ?? effectiveRollbackRev}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to roll back skill.');
    }
  };

  const handleImportPreview = async () => {
    setActionError(null);
    setActionNotice(null);
    if (!importUrl.trim()) {
      setActionError('Enter a repository URL to preview.');
      return;
    }
    try {
      const preview = await importMutation.mutateAsync({
        url: importUrl.trim(),
        subpath: importSubpath.trim() || undefined,
        bot_id: defaultBotId || undefined,
        preview: true,
      });
      setImportPreview(preview);
      setActionNotice('Preview loaded. Review bundle files and confirm import.');
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to preview skill import.');
    }
  };

  const handleImportConfirm = async () => {
    setActionError(null);
    setActionNotice(null);
    try {
      const res = await importMutation.mutateAsync({
        url: importUrl.trim(),
        subpath: importSubpath.trim() || undefined,
        commit_sha: importPreview?.commit_sha,
        bot_id: defaultBotId || undefined,
        preview: false,
      });
      const firstId = res.imported?.[0]?.id ?? res.id;
      if (firstId) setSelectedSkillId(firstId);
      setImportPreview(null);
      setImportOpen(false);
      setActionNotice(
        `Imported skill "${res.imported?.[0]?.name ?? res.name ?? 'bundle'}"${res.scripts_unapproved ? ' (scripts require digest approval before execution).' : '.'}`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to import skill.');
    }
  };

  const handleUploadLocalFile = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    if (!file) return;
    const targetPrefix =
      file.name.endsWith('.py') || file.name.endsWith('.sh')
        ? 'scripts/'
        : file.name.endsWith('.md') || file.name.endsWith('.txt') || file.name.endsWith('.json')
          ? 'references/'
          : 'assets/';
    setNewFilePath(`${targetPrefix}${file.name}`);

    const reader = new FileReader();
    const isBinary = targetPrefix === 'assets/';
    reader.onload = () => {
      if (isBinary && reader.result instanceof ArrayBuffer) {
        setNewFileEncoding('base64');
        setNewFileContent(encodeBase64(new Uint8Array(reader.result)));
      } else if (typeof reader.result === 'string') {
        setNewFileEncoding('utf8');
        setNewFileContent(reader.result);
      }
    };
    if (isBinary) {
      reader.readAsArrayBuffer(file);
    } else {
      reader.readAsText(file);
    }
  };

  const handleAddOrUpdateFile = async () => {
    if (!activeSkill?.id) return;
    setActionError(null);
    setActionNotice(null);
    const trimmedPath = newFilePath.trim();
    if (!trimmedPath) {
      setActionError('File path is required (e.g. scripts/summarize.py or references/guide.md).');
      return;
    }
    try {
      const res = await putFileMutation.mutateAsync({
        skillId: activeSkill.id,
        body: {
          path: trimmedPath,
          content: newFileContent,
          encoding: newFileEncoding,
          executable: isExecutableScriptPath(trimmedPath),
          base_revision: activeSkill.revision,
        },
      });
      setSelectedFilePath(trimmedPath);
      setActionNotice(
        `Saved file "${trimmedPath}" (rev ${res.revision ?? (activeSkill.revision ?? 1) + 1}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save skill file.');
    }
  };

  const handleSaveInlineFile = async () => {
    if (!activeSkill?.id || !effectiveFilePath || !isInlineFileReady || isBinaryInlineFile) return;
    setActionError(null);
    setActionNotice(null);
    const encoding = fileContentQuery.data?.encoding === 'base64' ? 'base64' : 'utf8';
    const existingEntry = files.find((f) => f.path === effectiveFilePath);
    try {
      const res = await putFileMutation.mutateAsync({
        skillId: activeSkill.id,
        body: {
          path: effectiveFilePath,
          content: inlineFileDraft,
          encoding,
          executable: existingEntry?.executable ?? isExecutableScriptPath(effectiveFilePath),
          base_revision: activeSkill.revision,
        },
      });
      setActionNotice(
        `Updated "${effectiveFilePath}" (rev ${res.revision ?? (activeSkill.revision ?? 1) + 1}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update file.');
    }
  };

  const handleDeleteFile = async (filePath: string) => {
    if (!activeSkill?.id || filePath === 'SKILL.md') return;
    setActionError(null);
    setActionNotice(null);
    try {
      const res = await deleteFileMutation.mutateAsync({
        skillId: activeSkill.id,
        path: filePath,
        baseRevision: activeSkill.revision,
      });
      if (selectedFilePath === filePath) {
        setSelectedFilePath('SKILL.md');
      }
      setActionNotice(
        `Deleted "${filePath}" (rev ${res.revision ?? (activeSkill.revision ?? 1) + 1}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to delete file.');
    }
  };

  const handleApproveScript = async (file: SkillFile) => {
    if (!activeSkill?.id || !file.path || !file.sha256) return;
    setActionError(null);
    setActionNotice(null);
    const runtime = detectScriptRuntime(file.path);
    try {
      await approveScriptMutation.mutateAsync({
        skillId: activeSkill.id,
        body: {
          script_path: file.path,
          script_sha256: file.sha256,
          runtime,
          revision: file.revision ?? activeSkill.revision,
        },
      });
      setActionNotice(
        `Approved script "${file.path}" (${runtime}, sha256 ${shortDigest(file.sha256)}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to approve script digest.');
    }
  };

  const handleRevokeScript = async (file: SkillFile) => {
    const approvalId = file.approval?.approval_id;
    if (!activeSkill?.id || !approvalId) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await revokeScriptMutation.mutateAsync({
        skillId: activeSkill.id,
        approvalId,
      });
      setActionNotice(`Revoked digest approval for "${file.path}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to revoke script approval.');
    }
  };

  const handleToggleBotAttachment = async () => {
    if (!activeSkill?.id || !effectiveAttachBotId || isOwnerBot) return;
    setActionError(null);
    setActionNotice(null);
    const skillId = activeSkill.id;
    const botId = effectiveAttachBotId;
    const botLabel = bots.find((b) => b.id === botId)?.name ?? botId;
    try {
      if (isAttachedToSelectedBot) {
        await detachBotMutation.mutateAsync({ botId, skillId });
        setActionNotice(`Detached "${activeSkill.name}" from bot ${botLabel}.`);
      } else {
        await attachBotMutation.mutateAsync({ botId, skillId });
        setActionNotice(`Attached "${activeSkill.name}" to bot ${botLabel}.`);
      }
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update bot skill attachment.');
    }
  };

  const handleDeleteSkill = async () => {
    if (!activeSkill?.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await deleteSkillMutation.mutateAsync(activeSkill.id);
      setActionNotice(`Deleted skill "${activeSkill.name ?? activeSkill.id}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to delete skill.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void skillsQuery.refetch();
    void botsQuery.refetch();
    if (effectiveAttachBotId) {
      void botSkillsQuery.refetch();
    }
    if (effectiveSkillId) {
      void skillDetailQuery.refetch();
      void revisionsQuery.refetch();
      void filesQuery.refetch();
    }
  };

  const savingSkill = createMutation.isPending || putFileMutation.isPending;

  return (
    <section data-testid="screen-skills" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Skills</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Browse, author, import, roll back, and manage multi-file skill bundles and digest-pinned scripts.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />

          <select
            aria-label="Filter skills by source"
            data-testid="skill-source-filter"
            value={sourceFilter}
            onChange={(e) => setSourceFilter(e.target.value as SkillSourceFilter)}
            className="hugo-focus-ring border px-2.5 py-1.5 text-sm"
            style={{
              backgroundColor: 'var(--hugo-fill-subtle)',
              borderColor: 'var(--hugo-fill-border-strong)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            {SOURCE_FILTERS.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>

          <PermissionGate require={{ obj: 'skill', act: 'write' }}>
            <Button
              variant="outline"
              data-testid="skill-import"
              disabled={!online || !personalSkillsAllowed}
              onClick={() => {
                setActionError(null);
                setImportOpen((prev) => !prev);
              }}
            >
              Import skill
            </Button>
            <Button
              variant="primary"
              data-testid="skill-new"
              disabled={!online || !personalSkillsAllowed}
              onClick={handleOpenNew}
            >
              New skill
            </Button>
          </PermissionGate>
        </div>
      </header>

      {!personalSkillsAllowed && (
        <TeamPolicyBanner
          testId="skills-personal-disabled-banner"
          title="Personal Skills are disabled by your Team"
          description="Your organization administrator has restricted skill creation and import to curated Team Skills."
        />
      )}

      {capabilities && (capabilities.team_skills?.length ?? 0) > 0 && (
        <TeamSharedSkillsSection
          items={capabilities.team_skills}
          accountName={capabilities.account_name || capabilities.account_slug}
        />
      )}

      {actionError !== null && (
        <div
          data-testid="skills-action-error"
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>{actionError}</span>
          <Button size="sm" variant="outline" onClick={handleRetryAll}>
            Retry
          </Button>
        </div>
      )}

      {actionNotice !== null && (
        <div
          data-testid="skills-action-notice"
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {actionNotice}
        </div>
      )}

      {/* Import skill flow: preview then add */}
      {importOpen && canWrite && personalSkillsAllowed && (
        <Card data-testid="skill-import-panel">
          <CardHeader>
            <div>
              <CardTitle>Import skill from Git repository</CardTitle>
              <CardDescription>
                Preview bundle contents first. Any imported Python or Bash scripts require explicit SHA-256 digest approval before execution.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <label className="space-y-1 text-sm">
                <span className="block font-medium">Repository URL</span>
                <Input
                  data-testid="skill-import-url"
                  value={importUrl}
                  onChange={(e) => {
                    setImportUrl(e.target.value);
                    setImportPreview(null);
                  }}
                />
              </label>
              <label className="space-y-1 text-sm">
                <span className="block font-medium">Folder subpath (optional)</span>
                <Input
                  data-testid="skill-import-subpath"
                  value={importSubpath}
                  onChange={(e) => {
                    setImportSubpath(e.target.value);
                    setImportPreview(null);
                  }}
                />
              </label>
            </div>

            {importPreview && (
              <div
                data-testid="skill-import-preview"
                className="space-y-2 border p-3 text-xs"
                style={{
                  backgroundColor: 'var(--hugo-surface-panel)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <strong>
                    Preview: {importPreview.owner ?? 'repo'}/{importPreview.repo ?? 'skills'} (
                    {importPreview.folder_path ?? 'root'})
                  </strong>
                  <StatusPill
                    tone={importPreview.scripts_unapproved ? 'warn' : 'ok'}
                    label={
                      importPreview.scripts_unapproved
                        ? 'Scripts unapproved (consent required)'
                        : 'Ready to import'
                    }
                  />
                </div>
                {importPreview.commit_sha && (
                  <div className="font-mono">Commit: {importPreview.commit_sha}</div>
                )}
                {importPreview.imported && importPreview.imported.length > 0 && (
                  <ul className="m-0 list-disc pl-4">
                    {importPreview.imported.map((item) => (
                      <li key={item.name ?? item.id}>
                        {item.name} — {item.description ?? 'Skill bundle'}
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </CardContent>
          <CardFooter>
            <Button
              variant="outline"
              data-testid="skill-import-preview-btn"
              disabled={importMutation.isPending}
              onClick={() => void handleImportPreview()}
            >
              {importMutation.isPending ? 'Checking…' : 'Preview import'}
            </Button>
            {importPreview && (
              <Button
                variant="primary"
                data-testid="skill-import-confirm"
                disabled={importMutation.isPending}
                onClick={() => void handleImportConfirm()}
              >
                {importMutation.isPending ? 'Importing…' : 'Confirm import'}
              </Button>
            )}
            <Button
              variant="ghost"
              onClick={() => {
                setImportOpen(false);
                setImportPreview(null);
              }}
            >
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      {/* SKILL.md Create / Edit editor */}
      {editorMode !== 'none' && canWrite && (editorMode !== 'create' || personalSkillsAllowed) && (
        <Card data-testid="skill-editor">
          <CardHeader>
            <div>
              <CardTitle>
                {editorMode === 'create' ? 'New skill (SKILL.md)' : `Edit ${activeSkill?.name ?? 'skill'}`}
              </CardTitle>
              <CardDescription>
                Author frontmatter and instructions. Saving creates a new immutable revision.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {editorMode === 'create' && bots.length > 0 && (
              <label className="block space-y-1 text-sm">
                <span className="font-medium">Owner bot</span>
                <select
                  aria-label="Owner bot"
                  data-testid="skill-editor-bot-select"
                  value={editorBotId}
                  onChange={(e) => setEditorBotId(e.target.value)}
                  className="hugo-focus-ring border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  {bots.map((bot) => (
                    <option key={bot.id} value={bot.id ?? ''}>
                      {bot.name ?? bot.id}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <label className="block space-y-1 text-sm">
              <span className="font-medium">SKILL.md</span>
              {editorMode === 'edit' && (editSkillMdQuery.isPending || editSkillMdQuery.isLoading) ? (
                <ScreenState state="loading" />
              ) : editorMode === 'edit' && editSkillMdQuery.isError ? (
                <ScreenState
                  state="error"
                  errorMessage={
                    editSkillMdQuery.error instanceof Error
                      ? editSkillMdQuery.error.message
                      : 'Unable to load SKILL.md for editing.'
                  }
                  onRetry={() => void editSkillMdQuery.refetch()}
                />
              ) : (
                <textarea
                  data-testid="skill-md-input"
                  rows={8}
                  value={editorSkillMd}
                  onChange={(e) => setEditorSkillMd(e.target.value)}
                  className="hugo-focus-ring w-full border p-2.5 font-mono text-xs"
                  style={{
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                />
              )}
            </label>
          </CardContent>
          <CardFooter>
            <Button
              variant="primary"
              data-testid="skill-save"
              disabled={savingSkill || !isEditSkillMdReady}
              onClick={() => void handleSaveSkill()}
            >
              {savingSkill ? 'Saving…' : 'Save skill'}
            </Button>
            <Button
              variant="ghost"
              disabled={savingSkill}
              onClick={() => {
                setEditorMode('none');
                setEditorSeededKey('');
              }}
            >
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      <ScreenState
        state={screenState}
        emptyTitle="No skills found"
        emptyDescription="Create a skill with SKILL.md or import a multi-file skill bundle."
        errorMessage={primaryError instanceof Error ? primaryError.message : 'Unable to load skills.'}
        onRetry={handleRetryAll}
        retryTestId="skills-retry"
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Skill list */}
          <div className="space-y-3 lg:col-span-4" data-testid="skills-list">
            {skills.map((skill) => {
              const selected = skill.id === effectiveSkillId;
              return (
                <Card
                  key={skill.id ?? skill.name}
                  data-testid="skill-card"
                  style={{
                    borderColor: selected
                      ? 'var(--hugo-identity-teal)'
                      : 'var(--hugo-fill-border)',
                  }}
                >
                  <CardHeader>
                    <button
                      type="button"
                      onClick={() => {
                        if (skill.id) {
                          setSelectedSkillId(skill.id);
                          setSelectedFilePath('SKILL.md');
                        }
                      }}
                      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left"
                    >
                      <CardTitle>{skill.name ?? 'Unnamed skill'}</CardTitle>
                      <CardDescription>{skill.description ?? 'No description'}</CardDescription>
                    </button>
                    <StatusPill
                      tone={skill.enabled === false ? 'warn' : 'ok'}
                      label={skill.enabled === false ? 'Disabled' : 'Enabled'}
                    />
                  </CardHeader>
                  <CardContent className="flex flex-wrap items-center gap-2 text-xs">
                    <StatusPill tone="info" label={skill.source ?? 'authored'} />
                    <span className="font-mono" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      rev {skill.revision ?? 1}
                    </span>
                    {skill.digest && (
                      <span className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                        sha256:{shortDigest(skill.digest)}
                      </span>
                    )}
                  </CardContent>
                </Card>
              );
            })}
          </div>

          {/* Selected skill workspace: Bundle Tree + File Editor + Script Digest Consent + Revisions + Bot Attachment */}
          <div className="space-y-4 lg:col-span-8">
            {activeSkill && (
              <>
                <Card data-testid="skill-detail-card">
                  <CardHeader>
                    <div>
                      <CardTitle>{activeSkill.name ?? 'Skill'}</CardTitle>
                      <CardDescription>
                        Revision {activeSkill.revision ?? 1} · Bundle digest:{' '}
                        <code>{shortDigest(activeSkill.digest)}</code>
                      </CardDescription>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <PermissionGate require={{ obj: 'skill', act: 'write' }}>
                        <Button size="sm" variant="outline" data-testid="skill-edit-btn" onClick={handleOpenEdit}>
                          Edit SKILL.md
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          data-testid="skill-delete-btn"
                          disabled={deleteSkillMutation.isPending}
                          onClick={() => void handleDeleteSkill()}
                        >
                          Delete
                        </Button>
                      </PermissionGate>
                    </div>
                  </CardHeader>

                  {/* Per-bot attachment controls (CR-003) */}
                  <CardContent className="space-y-4">
                    <div
                      data-testid="skill-bot-attachment-panel"
                      className="flex flex-wrap items-center justify-between gap-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center gap-2 text-sm">
                        <span className="font-medium">Bot attachment:</span>
                        {bots.length > 0 && (
                          <select
                            aria-label="Select bot for skill attachment"
                            data-testid="skill-bot-select"
                            value={effectiveAttachBotId}
                            onChange={(e) => setAttachBotId(e.target.value)}
                            className="border px-2 py-1 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {bots.map((bot) => (
                              <option key={bot.id} value={bot.id ?? ''}>
                                {bot.name ?? bot.id}
                              </option>
                            ))}
                          </select>
                        )}
                        <StatusPill
                          tone={isOwnerBot ? 'info' : isAttachedToSelectedBot ? 'ok' : 'idle'}
                          label={
                            isOwnerBot
                              ? 'Owner bot'
                              : isAttachedToSelectedBot
                                ? 'Attached'
                                : 'Not attached'
                          }
                        />
                      </div>

                      <PermissionGate require={{ obj: 'skill', act: 'write' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="skill-bot-attach"
                          disabled={
                            isOwnerBot ||
                            !effectiveAttachBotId ||
                            botSkillsQuery.isLoading ||
                            attachBotMutation.isPending ||
                            detachBotMutation.isPending
                          }
                          onClick={() => void handleToggleBotAttachment()}
                        >
                          {isOwnerBot
                            ? 'Owner bot'
                            : isAttachedToSelectedBot
                              ? 'Detach from bot'
                              : 'Attach to bot'}
                        </Button>
                      </PermissionGate>
                    </div>

                    {/* Multi-file bundle tree + script digest approval (CR-003, D-041) */}
                    <div className="grid grid-cols-1 gap-3 md:grid-cols-12">
                      <div
                        data-testid="skill-file-tree"
                        className="space-y-3 border p-3 md:col-span-5"
                        style={{
                          backgroundColor: 'var(--hugo-surface-panel)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="text-sm font-semibold">Bundle files ({files.length})</div>

                        {filesQuery.isPending ? (
                          <ScreenState state="loading" />
                        ) : filesQuery.error ? (
                          <ScreenState
                            state="error"
                            errorMessage={
                              filesQuery.error instanceof Error
                                ? filesQuery.error.message
                                : 'Unable to load files.'
                            }
                            onRetry={() => void filesQuery.refetch()}
                          />
                        ) : (
                          (['root', 'scripts', 'references', 'assets'] as const).map((section) => {
                            const items = groupedFiles[section];
                            if (items.length === 0) return null;
                            const heading =
                              section === 'root'
                                ? 'Manifest & SKILL.md'
                                : section === 'scripts'
                                  ? 'scripts/ (Python & Bash)'
                                  : section === 'references'
                                    ? 'references/'
                                    : 'assets/';
                            return (
                              <div key={section} className="space-y-1">
                                <div
                                  className="text-xs font-semibold uppercase tracking-wide"
                                  style={{ color: 'var(--hugo-ink-muted)' }}
                                >
                                  {heading}
                                </div>
                                <ul className="m-0 list-none space-y-1 p-0">
                                  {items.map((file) => {
                                    const path = file.path ?? '';
                                    const active = path === effectiveFilePath;
                                    const isScript = isExecutableScriptPath(path);
                                    const approved = file.approval?.approved === true;
                                    return (
                                      <li
                                        key={path}
                                        data-testid="skill-file-row"
                                        className="space-y-1 border px-2 py-1.5 text-xs"
                                        style={{
                                          borderColor: active
                                            ? 'var(--hugo-identity-teal)'
                                            : 'var(--hugo-fill-border)',
                                          borderRadius: 'var(--hugo-radius-sm)',
                                        }}
                                      >
                                        <div className="flex items-center justify-between gap-1">
                                          <button
                                            type="button"
                                            onClick={() => setSelectedFilePath(path)}
                                            className="cursor-pointer border-0 bg-transparent p-0 text-left font-mono"
                                            style={{ color: 'var(--hugo-ink-primary)' }}
                                          >
                                            {path}
                                          </button>
                                          <span style={{ color: 'var(--hugo-ink-muted)' }}>
                                            {file.size_bytes ?? 0} B
                                          </span>
                                        </div>

                                        {isScript && (
                                          <div className="flex flex-wrap items-center justify-between gap-1 pt-1">
                                            <StatusPill
                                              tone={approved ? 'ok' : 'warn'}
                                              label={
                                                approved
                                                  ? `Digest approved (${shortDigest(file.sha256)})`
                                                  : 'Approval required'
                                              }
                                            />
                                            {canAdmin && !approved && file.sha256 && (
                                              <Button
                                                size="sm"
                                                variant="primary"
                                                data-testid="skill-script-approve"
                                                disabled={approveScriptMutation.isPending}
                                                onClick={() => void handleApproveScript(file)}
                                              >
                                                Approve digest
                                              </Button>
                                            )}
                                            {canAdmin && approved && file.approval?.approval_id && (
                                              <Button
                                                size="sm"
                                                variant="ghost"
                                                data-testid="skill-script-revoke"
                                                disabled={revokeScriptMutation.isPending}
                                                onClick={() => void handleRevokeScript(file)}
                                              >
                                                Revoke
                                              </Button>
                                            )}
                                          </div>
                                        )}
                                      </li>
                                    );
                                  })}
                                </ul>
                              </div>
                            );
                          })
                        )}
                      </div>

                      {/* Selected file viewer / inline editor + add/upload file */}
                      <div className="space-y-3 md:col-span-7">
                        <div
                          data-testid="skill-file-editor"
                          className="space-y-2 border p-3"
                          style={{
                            backgroundColor: 'var(--hugo-surface-panel)',
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-md)',
                          }}
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div>
                              <div className="font-mono text-sm font-semibold">
                                {effectiveFilePath}
                              </div>
                              {activeFileMeta?.sha256 && (
                                <div className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                                  SHA-256: {activeFileMeta.sha256}
                                </div>
                              )}
                            </div>

                            {canWrite && effectiveFilePath !== 'SKILL.md' && activeFileMeta && (
                              <Button
                                size="sm"
                                variant="danger"
                                data-testid="skill-file-delete"
                                disabled={deleteFileMutation.isPending}
                                onClick={() => void handleDeleteFile(effectiveFilePath)}
                              >
                                Delete file
                              </Button>
                            )}
                          </div>

                          {files.length === 0 ? (
                            <ScreenState
                              state="empty"
                              emptyTitle="No bundle files yet"
                              emptyDescription='Use "Edit SKILL.md" or add a file below to populate this skill bundle.'
                            />
                          ) : fileContentQuery.isLoading ? (
                            <ScreenState state="loading" />
                          ) : fileContentQuery.isError ? (
                            <ScreenState
                              state="error"
                              errorMessage={
                                fileContentQuery.error instanceof Error
                                  ? fileContentQuery.error.message
                                  : `Unable to load "${effectiveFilePath}".`
                              }
                              onRetry={() => void fileContentQuery.refetch()}
                            />
                          ) : isBinaryInlineFile ? (
                            <div
                              data-testid="skill-file-binary-notice"
                              className="space-y-1 border p-2.5 text-xs"
                              style={{
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-secondary)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              <div className="font-medium">
                                Binary file (base64 encoded) — inline text editing is disabled.
                              </div>
                              <div>
                                Upload a replacement file below to update this binary asset safely.
                              </div>
                            </div>
                          ) : (
                            <textarea
                              aria-label={`Content of ${effectiveFilePath}`}
                              data-testid="skill-file-content-textarea"
                              rows={6}
                              readOnly={!canWrite || !isInlineFileReady}
                              value={inlineFileDraft}
                              onChange={(e) => setInlineFileDraft(e.target.value)}
                              className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                              style={{
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            />
                          )}

                          {canWrite && (
                            <Button
                              size="sm"
                              variant="outline"
                              data-testid="skill-file-save-inline"
                              disabled={
                                putFileMutation.isPending ||
                                !isInlineFileReady ||
                                isBinaryInlineFile
                              }
                              onClick={() => void handleSaveInlineFile()}
                            >
                              {putFileMutation.isPending ? 'Saving…' : 'Save file changes'}
                            </Button>
                          )}
                        </div>

                        {/* Add or upload new bundle file */}
                        <PermissionGate require={{ obj: 'skill', act: 'write' }}>
                          <div
                            data-testid="skill-file-add-panel"
                            className="space-y-2 border p-3"
                            style={{
                              backgroundColor: 'var(--hugo-surface-panel)',
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-md)',
                            }}
                          >
                            <div className="text-xs font-semibold">
                              Add or upload bundle file (scripts/*.py|*.sh, references/*, assets/*)
                            </div>

                            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                              <Input
                                aria-label="New file path"
                                data-testid="skill-file-path-input"
                                placeholder="scripts/summarize.py"
                                value={newFilePath}
                                onChange={(e) => setNewFilePath(e.target.value)}
                              />
                              <input
                                type="file"
                                aria-label="Upload skill bundle file"
                                data-testid="skill-file-upload"
                                onChange={handleUploadLocalFile}
                                className="text-xs"
                              />
                            </div>

                            <textarea
                              aria-label="New file content"
                              data-testid="skill-file-body-input"
                              rows={3}
                              value={newFileContent}
                              onChange={(e) => {
                                setNewFileEncoding('utf8');
                                setNewFileContent(e.target.value);
                              }}
                              className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                              style={{
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            />

                            <Button
                              size="sm"
                              variant="primary"
                              data-testid="skill-file-add"
                              disabled={putFileMutation.isPending}
                              onClick={() => void handleAddOrUpdateFile()}
                            >
                              {putFileMutation.isPending ? 'Adding…' : 'Add file to bundle'}
                            </Button>
                          </div>
                        </PermissionGate>
                      </div>
                    </div>
                  </CardContent>
                </Card>

                {/* Revision history & rollback */}
                <Card data-testid="skill-revisions-card">
                  <CardHeader>
                    <div>
                      <CardTitle>Revisions ({revisions.length})</CardTitle>
                      <CardDescription>
                        Every edit or bundle file update bumps the skill revision and canonical digest.
                      </CardDescription>
                    </div>
                    <PermissionGate require={{ obj: 'skill', act: 'write' }}>
                      <div className="flex flex-wrap items-center gap-2">
                        {priorRevisions.length > 0 && (
                          <select
                            aria-label="Select revision to roll back to"
                            data-testid="skill-rollback-select"
                            value={effectiveRollbackRev}
                            onChange={(e) =>
                              setRollbackRevision(
                                e.target.value === '' ? '' : Number(e.target.value),
                              )
                            }
                            className="border px-2 py-1 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {priorRevisions.map((rev) => (
                              <option key={rev.revision} value={rev.revision ?? ''}>
                                rev {rev.revision}
                              </option>
                            ))}
                          </select>
                        )}
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="skill-rollback"
                          disabled={effectiveRollbackRev === '' || rollbackMutation.isPending}
                          onClick={() => void handleRollback()}
                        >
                          {rollbackMutation.isPending ? 'Rolling back…' : 'Roll back'}
                        </Button>
                      </div>
                    </PermissionGate>
                  </CardHeader>

                  <CardContent>
                    {revisionsQuery.isPending ? (
                      <ScreenState state="loading" />
                    ) : revisions.length === 0 ? (
                      <ScreenState state="empty" emptyTitle="No revisions recorded yet" />
                    ) : (
                      <ul
                        className="m-0 list-none space-y-1.5 p-0"
                        data-testid="skill-revisions-list"
                      >
                        {revisions.map((rev) => {
                          const isCurrent = rev.revision === activeSkill.revision;
                          return (
                            <li
                              key={rev.id ?? `${rev.skill_id}-${rev.revision}`}
                              data-testid="skill-revision-row"
                              className="flex flex-wrap items-center justify-between gap-2 border px-3 py-1.5 text-xs"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                backgroundColor: 'var(--hugo-surface-panel)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              <span className="font-mono">
                                rev {rev.revision} · sha256:{shortDigest(rev.digest)}
                                {rev.author ? ` · ${rev.author}` : ''}
                              </span>
                              <StatusPill
                                tone={isCurrent ? 'ok' : 'idle'}
                                label={isCurrent ? 'Active' : 'Previous'}
                              />
                            </li>
                          );
                        })}
                      </ul>
                    )}
                  </CardContent>
                </Card>
              </>
            )}
          </div>
        </div>
      </ScreenState>
    </section>
  );
}

export default SkillsRoute;
