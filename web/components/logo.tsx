export function Logo({ className = "h-7 w-7", strokeWidth = 20 }: { className?: string; strokeWidth?: number }) {
  return (
    <svg viewBox="0 0 256 256" className={className} aria-hidden="true">
      <g
        fill="none"
        stroke="currentColor"
        strokeWidth={strokeWidth}
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <ellipse cx="128" cy="128" rx="104" ry="34" transform="rotate(-18 128 128)" />
        <circle cx="128" cy="128" r="58" />
        <circle cx="106" cy="108" r="12" />
      </g>
    </svg>
  );
}
