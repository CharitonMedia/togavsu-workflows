// ref: screens 09-10 (MyCase workflows IA reference)
import { requireAdminSession } from "@/lib/auth-guard";
import Link from "next/link";
import { SettingsPlaceholder } from "@/components/settings/SettingsPlaceholder";

export const dynamic = "force-dynamic";

export default async function WorkflowsPage() {
  await requireAdminSession();

  return (
    <SettingsPlaceholder
      title="Workflows"
      description="Set up deterministic workflows that fire when a trigger condition is met: assign tasks, attach documents, and send messages automatically. Future workflow types include automated document generation and automated messaging. Two workflows are already running operationally."
      pillText="Configurable workflows: pending a future update"
    >
      {/* Live workflows running now */}
      <div
        style={{
          background: "white",
          border: "1px solid var(--stone-200)",
          borderRadius: 8,
          padding: "16px 20px",
          marginBottom: 20,
          maxWidth: 560,
        }}
      >
        <div
          style={{
            fontSize: 11,
            fontWeight: 700,
            letterSpacing: "0.06em",
            textTransform: "uppercase",
            color: "var(--stone-400)",
            marginBottom: 12,
          }}
        >
          Workflows running now
        </div>
        <div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
            <div>
              <div style={{ fontSize: 14, fontWeight: 600, color: "var(--stone-950)" }}>
                Doc-Tender
              </div>
              <div style={{ fontSize: 12, color: "var(--stone-600)", marginTop: 2 }}>
                Nightly pipeline that labels and names incoming client documents.
              </div>
            </div>
            <Link
              href="/labels/review"
              style={{
                fontSize: 12,
                color: "var(--copper-600)",
                textDecoration: "none",
                fontWeight: 600,
                flexShrink: 0,
                marginLeft: 16,
              }}
            >
              View review queue
            </Link>
          </div>
          <div
            style={{
              borderTop: "1px solid var(--stone-100)",
              paddingTop: 10,
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
            }}
          >
            <div>
              <div style={{ fontSize: 14, fontWeight: 600, color: "var(--stone-950)" }}>
                Discovery Processor
              </div>
              <div style={{ fontSize: 12, color: "var(--stone-600)", marginTop: 2 }}>
                Extracts and organizes discovery documents for matter review.
              </div>
            </div>
            <Link
              href="/discovery"
              style={{
                fontSize: 12,
                color: "var(--copper-600)",
                textDecoration: "none",
                fontWeight: 600,
                flexShrink: 0,
                marginLeft: 16,
              }}
            >
              Open discovery
            </Link>
          </div>
        </div>
      </div>
    </SettingsPlaceholder>
  );
}
