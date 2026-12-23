// The colors to choose from, in rainbow order. Each comes with the ones from the
// Rails app it's shown instead of, so saved colors stay as they are.
const RAINBOW: Record<string, string[]> = {
  "#ee6055": ["#dc2626", "#db5a54", "var(--color-destructive)"], // Coral
  "#ff9b85": ["#b45309", "#eb5429"], // Salmon
  "#ffab5e": ["#f97316", "#e99537"], // Tangerine
  "#d9a679": ["#d97706"], // Sand
  "#ffd97d": ["#eab308"], // Jasmine
  "#f7ec6e": [], // Lemon
  "#d3ee6b": ["#10b981"], // Pear
  "#aaf683": ["#407706"], // Light green
  "#7fcb7f": ["#4da568"], // Fern
  "#60d394": ["#22c55e", "#6ad28a", "var(--color-success)"], // Emerald
  "#3fb68b": ["#059669"], // Jungle
  "#5edfd0": ["#14b8a6"], // Turquoise
  "#4db6cf": ["#0284c7"], // Lagoon
  "#a5ddf8": ["#61c9ea"], // Ice
  "#66c4f7": ["#0ea5e9"], // Sky
  "#5fa3f5": ["#3b82f6"], // Azure
  "#7c8cf8": ["#2563eb", "#6471eb"], // Indigo
  "#a98bf7": ["#6366f1", "#805dee"], // Violet
  "#8f6fe8": ["#7c3aed"], // Grape
  "#d58bf2": ["#a855f7", "#c44fe9"], // Orchid
  "#ff8fc7": ["#df4e92"], // Pink
  "#f76c94": ["#e11d48"], // Rose
  "#a9adb8": ["#6b7280", "#737373", "var(--color-gray-500)"], // Grey
};

export const COLORS = Object.keys(RAINBOW);

const SHOWN = new Map(Object.entries(RAINBOW).flatMap(([color, replaced]) => [color, ...replaced].map((saved) => [saved, color] as const)));

// Someone's own color is softened, so dark icons can be read on it.
export const shownColor = (saved: string) => SHOWN.get(saved.toLowerCase()) ?? `color-mix(in oklab, ${saved} 60%, white)`;
