export const numberFormatter = new Intl.NumberFormat("en-US");

export class FormError extends Error {
  constructor(message, field) {
    super(message);
    this.field = field;
  }
}

export function cloneValue(value) {
  return value === undefined ? undefined : JSON.parse(JSON.stringify(value));
}

export function compactPayload(value) {
  if (Array.isArray(value)) return value.map((item) => compactPayload(item));
  if (value && typeof value === "object") {
    const result = {};
    Object.entries(value).forEach(([key, item]) => {
      const compacted = compactPayload(item);
      const emptyObject = compacted && typeof compacted === "object"
        && !Array.isArray(compacted) && !Object.keys(compacted).length;
      if (compacted === "" || compacted === undefined || emptyObject) return;
      result[key] = compacted;
    });
    return result;
  }
  return value;
}

export function formatByteSize(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes < 1024) return `${numberFormatter.format(bytes)} B`;
  const units = ["KB", "MB", "GB"];
  let value = bytes;
  let unitIndex = -1;
  do {
    value /= 1024;
    unitIndex += 1;
  } while (value >= 1024 && unitIndex < units.length - 1);
  return `${formatDecimal(value, value >= 10 ? 1 : 2)} ${units[unitIndex]}`;
}

export function formatDateTime(value) {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString("en-US", { hour12: false });
}

export function formatDecimal(value, digits = 6) {
  const numberValue = Number(value);
  if (!Number.isFinite(numberValue)) return String(value ?? "—");
  const absoluteValue = Math.abs(numberValue);
  if (absoluteValue !== 0 && (absoluteValue < 0.0001 || absoluteValue >= 1000000)) {
    return numberValue.toExponential(4);
  }
  const formatted = numberValue.toFixed(digits).replace(/\.?0+$/, "");
  return formatted === "-0" ? "0" : formatted;
}

export function nonNegativeInteger(value, fallback) {
  const numberValue = Number(value);
  return Number.isInteger(numberValue) && numberValue >= 0 ? numberValue : fallback;
}

export async function readResponse(response) {
  const text = await response.text();
  if (!text) return { text: "", data: undefined };
  try {
    return { text, data: JSON.parse(text) };
  } catch {
    return { text, data: undefined };
  }
}
