import type { ReactNode } from "react";

export function Notice({
  children,
  error = false,
}: {
  children: ReactNode;
  error?: boolean;
}) {
  return (
    <p
      className={error ? "notice error" : "notice"}
      role={error ? "alert" : "status"}
    >
      {children}
    </p>
  );
}

export function Field({
  children,
  title,
}: {
  children: ReactNode;
  title: string;
}) {
  return (
    <label className="field">
      {title}
      {children}
    </label>
  );
}

export function Heading({
  title,
  children,
}: {
  title: string;
  children?: ReactNode;
}) {
  return (
    <div className="heading">
      <h1>{title}</h1>
      {children}
    </div>
  );
}

export function Metric({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <div className="metric">
      <dt>{title}</dt>
      <dd>{children}</dd>
    </div>
  );
}

export function JSONView({ data }: { data: unknown }) {
  return <pre>{JSON.stringify(data, null, 2)}</pre>;
}
