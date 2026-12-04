import Link from "next/link";
import WorkersTable from "@/components/WorkersTable";

export default function Home() {
  return (
    <main className="mx-auto flex w-full max-w-6xl flex-1 flex-col gap-6 px-6 py-10">
      <header className="flex flex-wrap items-baseline justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Team Compute</h1>
          <p className="mt-1 text-sm text-zinc-500">
            Live view of every worker registered with the coordinator.
          </p>
        </div>
        <Link
          href="/chat"
          className="rounded border border-zinc-300 px-3 py-1 text-sm font-medium text-zinc-700 hover:bg-zinc-100 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-900"
        >
          Chat
        </Link>
      </header>
      <WorkersTable />
    </main>
  );
}
