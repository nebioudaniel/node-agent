import WorkersTable from "@/components/WorkersTable";

export default function Home() {
  return (
    <main className="mx-auto flex w-full max-w-6xl flex-1 flex-col gap-6 px-6 py-10">
      <header>
        <h1 className="text-2xl font-bold tracking-tight">Team Compute</h1>
        <p className="mt-1 text-sm text-zinc-500">
          Live view of every worker registered with the coordinator.
        </p>
      </header>
      <WorkersTable />
    </main>
  );
}
