import type { Op } from "../api/types";
import { OPS, type ClauseForm, type ValueType } from "../lib/targeting";

const placeholder: Partial<Record<Op, string>> = {
  in: "pro, enterprise",
  matches: "^.+@example\\.com$",
  before: "2026-01-01T00:00:00Z",
  after: "2026-01-01T00:00:00Z",
  semVerLessThan: "2.0.0",
  semVerGreaterThan: "2.0.0",
  semVerEqual: "2.0.0",
  segmentMatch: "beta-testers",
};

export function ClauseEditor({
  clause,
  onChange,
  onRemove,
  segments,
  index,
  allowSegments = true,
}: {
  clause: ClauseForm;
  onChange: (c: ClauseForm) => void;
  onRemove: () => void;
  segments: string[];
  index: number;
  allowSegments?: boolean;
}) {
  const isSegment = clause.op === "segmentMatch";
  const set = (patch: Partial<ClauseForm>) => onChange({ ...clause, ...patch });
  return (
    <div className="clause" data-testid="clause">
      {isSegment ? (
        <span className="small muted">context</span>
      ) : (
        <input aria-label={`Attribute ${index + 1}`} placeholder="attribute (e.g. email)" value={clause.attribute} onChange={(e) => set({ attribute: e.target.value })} />
      )}
      <select aria-label={`Operator ${index + 1}`} value={(clause.negate ? "!" : "") + clause.op} onChange={(e) => set({ op: e.target.value.replace(/^!/, "") as Op, negate: e.target.value.startsWith("!") })}>
        {OPS.filter((o) => allowSegments || o.op !== "segmentMatch").map((o) => (
          <option key={o.op} value={o.op}>
            {o.label}
          </option>
        ))}
        <option value="!in">is not one of</option>
        {allowSegments && <option value="!segmentMatch">is not in segment</option>}
      </select>
      {isSegment ? (
        <select aria-label={`Segment ${index + 1}`} value={clause.values} onChange={(e) => set({ values: e.target.value })}>
          <option value="">choose a segment…</option>
          {segments.map((s) => (
            <option key={s}>{s}</option>
          ))}
        </select>
      ) : (
        <input aria-label={`Values ${index + 1}`} placeholder={placeholder[clause.op] ?? "comma-separated values"} value={clause.values} onChange={(e) => set({ values: e.target.value })} />
      )}
      {clause.op === "in" ? (
        <select aria-label={`Value type ${index + 1}`} value={clause.valueType} onChange={(e) => set({ valueType: e.target.value as ValueType })}>
          <option value="text">text</option>
          <option value="number">number</option>
          <option value="boolean">boolean</option>
        </select>
      ) : (
        <span />
      )}
      <button type="button" className="link" aria-label={`Remove condition ${index + 1}`} onClick={onRemove}>
        ✕
      </button>
    </div>
  );
}
