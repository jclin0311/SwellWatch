// A quiet beach scene for page headers: soft sky, hills, sea and sand.

// A row of gentle wave crests from x=0 to 1200 at height y.
function waves(y: number, length: number, height: number) {
  let d = `M0 ${y}`;
  for (let x = 0; x < 1200; x += length) d += ` q ${length / 2} ${-height} ${length} 0`;
  return d;
}

export function Scenery({ className = "" }: { className?: string }) {
  return (
    <svg viewBox="0 0 1200 260" preserveAspectRatio="xMidYMax slice" className={className} aria-hidden="true">
      <defs>
        <linearGradient id="sky" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#dfe9e2" />
          <stop offset="1" stopColor="#f3eee1" />
        </linearGradient>
        <linearGradient id="sea" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#bcd5cf" />
          <stop offset="1" stopColor="#a2c2bb" />
        </linearGradient>
        <linearGradient id="fade" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0.55" stopColor="#f3eee1" stopOpacity="0" />
          <stop offset="1" stopColor="#f3eee1" />
        </linearGradient>
      </defs>

      <rect width="1200" height="260" fill="url(#sky)" />
      <circle cx="960" cy="68" r="36" fill="#f6e8bd" opacity="0.85" />
      <g fill="#ffffff" opacity="0.55">
        <ellipse cx="760" cy="60" rx="60" ry="12" />
        <ellipse cx="800" cy="50" rx="36" ry="12" />
        <ellipse cx="1090" cy="96" rx="48" ry="9" />
      </g>

      {/* distant headland and hills */}
      <path d="M0 150 C 120 118 230 122 330 140 S 560 112 700 136 S 930 120 1040 132 S 1160 128 1200 134 V180 H0Z" fill="#c9d6b6" />
      <path d="M560 150 C 640 120 760 118 860 146 Z" fill="#b5c79f" />

      {/* sea */}
      <rect x="0" y="150" width="1200" height="110" fill="url(#sea)" />
      <path d={waves(172, 80, 6)} fill="none" stroke="#e8f1ee" strokeWidth="2" opacity="0.8" />
      <path d={waves(192, 110, 7)} fill="none" stroke="#e8f1ee" strokeWidth="2" opacity="0.6" />
      <path d={waves(210, 140, 8)} fill="none" stroke="#f4f8f6" strokeWidth="3" opacity="0.7" />

      {/* a small sailboat */}
      <g transform="translate(700 150)">
        <path d="M0 0 L26 0 L20 8 L6 8 Z" fill="#9a7650" />
        <path d="M13 -2 L13 -34 L28 -4 Z" fill="#fbf8f0" />
        <path d="M11 -4 L11 -26 L0 -4 Z" fill="#e4ebd8" />
      </g>

      {/* sand */}
      <path d="M0 226 C 220 208 420 218 620 214 S 1000 204 1200 216 V260 H0Z" fill="#ebe1c9" />

      {/* palm on the right */}
      <g transform="translate(1090 232)">
        <path d="M0 0 C 4 -40 14 -78 34 -104" fill="none" stroke="#7a5a3a" strokeWidth="7" strokeLinecap="round" />
        <g fill="#5c7a4f">
          <path d="M34 -104 C 10 -118 -20 -112 -38 -94 C -12 -104 12 -104 34 -104Z" />
          <path d="M34 -104 C 56 -124 86 -122 102 -104 C 80 -112 56 -110 34 -104Z" />
          <path d="M34 -104 C 30 -132 46 -150 66 -154 C 52 -140 42 -122 34 -104Z" />
          <path d="M34 -104 C 10 -96 -4 -76 -6 -58 C 6 -76 18 -92 34 -104Z" />
          <path d="M34 -104 C 58 -96 76 -78 80 -60 C 66 -78 50 -94 34 -104Z" />
        </g>
      </g>

      <rect width="1200" height="260" fill="url(#fade)" />
    </svg>
  );
}
