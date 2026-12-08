// US zones first, then every zone the browser knows, so any time zone works.

const common: [string, string][] = [
  ["America/Los_Angeles", "Pacific Time (Los Angeles)"],
  ["America/Denver", "Mountain Time (Denver)"],
  ["America/Phoenix", "Arizona (Phoenix)"],
  ["America/Chicago", "Central Time (Chicago)"],
  ["America/New_York", "Eastern Time (New York)"],
  ["America/Anchorage", "Alaska (Anchorage)"],
  ["Pacific/Honolulu", "Hawaii (Honolulu)"],
];

const commonIds = new Set(common.map(([id]) => id));
const all = Intl.supportedValuesOf("timeZone").filter((z) => !commonIds.has(z));

export function TimeZoneSelect({ value, onChange }: { value: string; onChange: (tz: string) => void }) {
  const known = commonIds.has(value) || all.includes(value);
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)} className="field">
      {!known && <option value={value}>{value}</option>}
      <optgroup label="United States">
        {common.map(([id, label]) => (
          <option key={id} value={id}>
            {label}
          </option>
        ))}
      </optgroup>
      <optgroup label="All time zones">
        {all.map((z) => (
          <option key={z} value={z}>
            {z.replaceAll("_", " ")}
          </option>
        ))}
      </optgroup>
    </select>
  );
}
