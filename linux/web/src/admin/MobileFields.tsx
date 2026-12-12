import type { Camera, RecordingServer } from "../shared/api";

type Policy = NonNullable<Camera["mobile"]>;

export function MobileFields({ policy, setPolicy, servers, owner }: {
  policy: Policy;
  setPolicy: (value: Policy) => void;
  servers: RecordingServer[];
  owner?: RecordingServer;
}) {
  const update = (patch: Partial<Policy>) => setPolicy({ ...policy, ...patch });
  return <fieldset>
    <legend>Mobile Camera</legend>
    <p>{owner ? `${owner.name} · ${owner.revoked ? "Revoked" : owner.online ? "Connected" : "Offline"} · Last seen ${owner.lastSeenAt ? new Date(owner.lastSeenAt).toLocaleString() : "unknown"}`
      : "Enroll a dedicated recording server in Servers and connect it in onboard mode."}</p>
    <p>Continuous onboard recording. Viewing uses device bandwidth. A full disk stops recording. Unarchived footage is never overwritten.</p>
    <label><input type="checkbox" checked={policy.persistentMetadata ?? true}
      onChange={e => update({ persistentMetadata: e.target.checked })}/> Show recording metadata while offline</label>
    {owner?.storage?.diskFreeBytes !== undefined && <p>Onboard free space · {(owner.storage.diskFreeBytes / 2 ** 30).toFixed(1)} GiB</p>}
    {owner?.archive && <p role="status">
      {owner.archive.backlog} unarchived · Last verified transfer {owner.archive.lastCommit ? new Date(owner.archive.lastCommit).toLocaleString() : "none"}
      {owner.archive.paused && policy.automaticArchive && " · Paused. Check the approved network, metering and archive storage."}
    </p>}
    <label><input type="checkbox" checked={!!policy.automaticArchive}
      onChange={e => update({ automaticArchive: e.target.checked })}/> Automatic archive upload</label>
    {policy.automaticArchive && <>
      <label className="field">Archive recording server
        <select required value={policy.archiveRecorderId ?? ""} onChange={e => update({ archiveRecorderId: e.target.value })}>
          <option value="">Choose…</option>
          {servers.filter(s => !s.revoked && !s.capabilities?.onboard && s.id !== owner?.id)
            .map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
      </label>
      <label className="field">Approved networks (one NetworkManager connection UUID per line)
        <textarea required value={policy.approvedNetworks?.join("\n") ?? ""}
          onChange={e => update({ approvedNetworks: e.target.value.split("\n") })}/>
      </label>
      <label className="field">Onboard retention after verified archive
        <select value={policy.retention ?? "keep"} onChange={e => update({
          retention: e.target.value as Policy["retention"], delayHours: e.target.value === "delay" ? 24 : 0,
        })}>
          <option value="keep">Keep</option>
          <option value="delete">Delete after verification</option>
          <option value="delay">Keep for a duration</option>
        </select>
      </label>
      {policy.retention === "delay" && <label className="field">Hours to keep
        <input required type="number" min={1} max={87600} value={policy.delayHours ?? ""}
          onChange={e => update({ delayHours: Number(e.target.value) })}/>
      </label>}
    </>}
  </fieldset>;
}
