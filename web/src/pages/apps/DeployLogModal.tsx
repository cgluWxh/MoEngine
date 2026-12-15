import { useState } from 'react'
import { CheckCircle2, Loader2, XCircle } from 'lucide-react'
import { appApi, useAppTask, useDeployLog } from '@/api/hooks'
import { Button } from '@/ui/Button'
import { Modal } from '@/ui/Modal'
import { LogView } from './LogView'

/** 一次部署的实时日志。服务器上的检出有本地改动、或不能快进时，提供“丢弃改动并重试”。 */
export function DeployLogModal({ appId, deployId, onClose }: { appId: string; deployId: number | null; onClose: () => void }) {
  const [retry, setRetry] = useState<number | null>(null)
  const current = retry ?? deployId
  const log = useDeployLog(current)
  const { busy, run } = useAppTask(appId)
  const status = log.deploy?.status ?? 'running'
  const canForce = status === 'failed' && !!log.deploy?.error?.includes('use force')

  return (
    <Modal
      open={deployId !== null}
      onOpenChange={(open) => {
        if (!open) {
          setRetry(null)
          onClose()
        }
      }}
      title={`部署 #${current ?? ''}`}
      description={appId}
      width={720}
      footer={
        <>
          {canForce && (
            <Button
              variant="danger"
              loading={busy === 'force'}
              onClick={async () => {
                const out = await run('force', () => appApi.pull(appId, true))
                if (out) setRetry(out.deploy_id)
              }}
            >
              丢弃改动并重试
            </Button>
          )}
          <Button onClick={onClose}>关闭</Button>
        </>
      }
    >
      <div className="mb-3 flex items-center gap-2 text-sm font-semibold">
        {status === 'running' ? (
          <>
            <Loader2 className="size-4 animate-spin text-warn" />
            <span className="text-warn">部署中…</span>
          </>
        ) : status === 'success' ? (
          <>
            <CheckCircle2 className="size-4 text-ok" />
            <span className="text-ok">部署成功</span>
          </>
        ) : (
          <>
            <XCircle className="size-4 text-danger" />
            <span className="text-danger">部署失败</span>
          </>
        )}
      </div>
      <LogView text={log.text} empty="等待输出…" className="h-[min(50dvh,420px)]" />
      {log.error && <p className="mt-2 text-sm text-danger">{log.error}</p>}
    </Modal>
  )
}
