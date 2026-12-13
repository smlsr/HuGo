import { useState } from 'react';
import { Button, Card, CardContent, CardDescription, CardHeader, CardTitle, StatusPill } from '../../components/ui';
import { useOnlineStatus } from '../../app/auth';
import { RunTransferAttachmentsScreen } from './RunTransferAttachmentsScreen';

export interface RoutinesOutputBridgeProps {
  onOpenRoutineOutput?: (routineId: string, fireId: string) => void;
}

export function RoutinesOutputBridge({ onOpenRoutineOutput }: RoutinesOutputBridgeProps) {
  const online = useOnlineStatus();
  const [openedFire, setOpenedFire] = useState<{ routineId: string; fireId: string } | null>(null);

  return (
    <section data-testid="screen-routines" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Routines</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Scheduled runs, standing attachments, and routine run outputs.
          </p>
        </div>
        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
      </header>

      <Card>
        <CardHeader>
          <CardTitle>Recent Routine Fires</CardTitle>
          <CardDescription>Open a routine fire output to inspect summary, sentinel, and output files.</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="font-medium">Daily Digest (rt_01)</div>
            <div className="font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
              fire_01 · Normal output
            </div>
          </div>
          <Button
            data-testid="routine-run-output"
            variant="primary"
            size="sm"
            onClick={() => {
              if (onOpenRoutineOutput) {
                onOpenRoutineOutput('rt_01', 'fire_01');
              } else {
                setOpenedFire({ routineId: 'rt_01', fireId: 'fire_01' });
              }
            }}
          >
            View routine output
          </Button>
        </CardContent>
      </Card>

      {openedFire && (
        <RunTransferAttachmentsScreen
          routineId={openedFire.routineId}
          fireId={openedFire.fireId}
        />
      )}
    </section>
  );
}
