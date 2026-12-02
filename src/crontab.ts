// Parse standard five-field crontab entries and common @-aliases into local-time schedules.
export type CronField = {
  readonly wildcard: boolean;
  readonly values: ReadonlySet<number>;
};

export type CrontabEntry = {
  readonly line: number;
  readonly schedule: string;
  readonly command: string;
  readonly environment: Readonly<Record<string, string>>;
  readonly reboot: boolean;
  readonly minute: CronField;
  readonly hour: CronField;
  readonly dayOfMonth: CronField;
  readonly month: CronField;
  readonly dayOfWeek: CronField;
};

const monthNames = new Map(
  ["JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"]
    .map((name, index) => [name, index + 1] as const),
);

const dayNames = new Map(
  ["SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"]
    .map((name, index) => [name, index] as const),
);

const aliases = new Map([
  ["@hourly", "0 * * * *"],
  ["@daily", "0 0 * * *"],
  ["@midnight", "0 0 * * *"],
  ["@weekly", "0 0 * * 0"],
  ["@monthly", "0 0 1 * *"],
  ["@yearly", "0 0 1 1 *"],
  ["@annually", "0 0 1 1 *"],
]);

export function parseCrontab(text: string): readonly CrontabEntry[] {
  const entries: CrontabEntry[] = [];
  let environment: Record<string, string> = {};
  const lines = text.split(/\r?\n/);
  for (let index = 0; index < lines.length; index += 1) {
    const lineNumber = index + 1;
    const line = lines[index]?.trim() ?? "";
    if (line === "" || line.startsWith("#")) continue;

    const assignment = /^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/.exec(line);
    if (assignment !== null) {
      const name = assignment[1];
      const value = assignment[2];
      if (name === undefined || value === undefined) continue;
      environment = { ...environment, [name]: environmentValue(value) };
      continue;
    }

    const alias = /^(@\S+)\s+(.+)$/.exec(line);
    if (alias !== null) {
      const name = alias[1]?.toLowerCase();
      const command = alias[2]?.trim();
      if (name === undefined || command === undefined || command === "") {
        throw cronError(lineNumber, "command is required");
      }
      if (name === "@reboot") {
        entries.push({
          line: lineNumber,
          schedule: name,
          command,
          environment: { ...environment },
          reboot: true,
          ...parseFields(lineNumber, "0", "0", "1", "1", "0"),
        });
        continue;
      }
      const schedule = aliases.get(name);
      if (schedule === undefined) throw cronError(lineNumber, `unsupported alias ${name}`);
      const [minute, hour, dayOfMonth, month, dayOfWeek] = schedule.split(" ");
      entries.push({
        line: lineNumber,
        schedule,
        command,
        environment: { ...environment },
        reboot: false,
        ...parseFields(
          lineNumber,
          minute ?? "0",
          hour ?? "0",
          dayOfMonth ?? "1",
          month ?? "1",
          dayOfWeek ?? "0",
        ),
      });
      continue;
    }

    const fields = /^(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(.+)$/.exec(line);
    if (fields === null) throw cronError(lineNumber, "expected five schedule fields and a command");
    const command = fields[6]?.trim();
    if (command === undefined || command === "") throw cronError(lineNumber, "command is required");
    entries.push({
      line: lineNumber,
      schedule: fields.slice(1, 6).join(" "),
      command,
      environment: { ...environment },
      reboot: false,
      ...parseFields(
        lineNumber,
        fields[1] ?? "",
        fields[2] ?? "",
        fields[3] ?? "",
        fields[4] ?? "",
        fields[5] ?? "",
      ),
    });
  }
  return entries;
}

export function cronMatches(entry: CrontabEntry, date: Date): boolean {
  if (entry.reboot) return false;
  if (
    !entry.minute.values.has(date.getMinutes()) ||
    !entry.hour.values.has(date.getHours()) ||
    !entry.month.values.has(date.getMonth() + 1)
  ) {
    return false;
  }
  const dayOfMonth = entry.dayOfMonth.values.has(date.getDate());
  const dayOfWeek = entry.dayOfWeek.values.has(date.getDay());
  if (!entry.dayOfMonth.wildcard && !entry.dayOfWeek.wildcard) {
    return dayOfMonth || dayOfWeek;
  }
  return dayOfMonth && dayOfWeek;
}

function parseFields(
  line: number,
  minute: string,
  hour: string,
  dayOfMonth: string,
  month: string,
  dayOfWeek: string,
): Pick<CrontabEntry, "minute" | "hour" | "dayOfMonth" | "month" | "dayOfWeek"> {
  return {
    minute: parseField(line, "minute", minute, 0, 59),
    hour: parseField(line, "hour", hour, 0, 23),
    dayOfMonth: parseField(line, "day-of-month", dayOfMonth, 1, 31),
    month: parseField(line, "month", month, 1, 12, monthNames),
    dayOfWeek: parseField(line, "day-of-week", dayOfWeek, 0, 7, dayNames, true),
  };
}

function parseField(
  line: number,
  name: string,
  source: string,
  minimum: number,
  maximum: number,
  names?: ReadonlyMap<string, number>,
  normalizeSunday = false,
): CronField {
  const values = new Set<number>();
  for (const item of source.split(",")) {
    if (item === "") throw cronError(line, `invalid ${name} field ${source}`);
    const [base, stepSource, extra] = item.split("/");
    if (extra !== undefined) throw cronError(line, `invalid ${name} field ${source}`);
    const step = stepSource === undefined ? 1 : positiveInteger(line, name, stepSource);
    let start: number;
    let end: number;
    if (base === "*") {
      start = minimum;
      end = maximum;
    } else if (base?.includes("-")) {
      const [left, right, trailing] = base.split("-");
      if (trailing !== undefined) throw cronError(line, `invalid ${name} range ${base}`);
      start = fieldValue(line, name, left ?? "", minimum, maximum, names);
      end = fieldValue(line, name, right ?? "", minimum, maximum, names);
      if (start > end) throw cronError(line, `invalid descending ${name} range ${base}`);
    } else {
      start = fieldValue(line, name, base ?? "", minimum, maximum, names);
      end = stepSource === undefined ? start : maximum;
    }
    for (let value = start; value <= end; value += step) {
      values.add(normalizeSunday && value === 7 ? 0 : value);
    }
  }
  return { wildcard: source === "*", values };
}

function fieldValue(
  line: number,
  name: string,
  source: string,
  minimum: number,
  maximum: number,
  names?: ReadonlyMap<string, number>,
): number {
  if (source === "") throw cronError(line, `invalid ${name} value`);
  const named = names?.get(source.toUpperCase());
  const value = named ?? Number(source);
  if (!Number.isSafeInteger(value) || value < minimum || value > maximum) {
    throw cronError(line, `invalid ${name} value ${source}`);
  }
  return value;
}

function positiveInteger(line: number, name: string, source: string): number {
  const value = Number(source);
  if (!Number.isSafeInteger(value) || value <= 0 || source === "") {
    throw cronError(line, `invalid ${name} step ${source}`);
  }
  return value;
}

function environmentValue(source: string): string {
  const value = source.trim();
  if (
    value.length >= 2 &&
    ((value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'")))
  ) {
    return value.slice(1, -1);
  }
  return value;
}

function cronError(line: number, message: string): Error {
  return new Error(`crontab line ${line}: ${message}`);
}
