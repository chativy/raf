// Input text is parsed as JSON when valid and otherwise wrapped as text.

export function parseInputValue(value: string): unknown {
  try {
    return JSON.parse(value) as unknown;
  } catch {
    return { text: value };
  }
}

export function serializeInputValue(value: string): string {
  return JSON.stringify(parseInputValue(value));
}
