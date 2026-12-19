import React from "react";
import Link from "@docusaurus/Link";
import { useLocation } from "@docusaurus/router";
import styles from "./OperatorGallery.module.css";

const examples = [
  ["if", "Choose between two branches using an exit code."],
  ["switch", "Select a case by exit code or take the default branch."],
  [
    "repeat",
    "Run one activity three times. Select the stack to inspect the loop.",
  ],
  ["foreach", "Pass red, blue and green to the same command."],
  ["matrix", "Combine two rates and two models into four tasks."],
  ["pipeline", "Overlap the stages of independent items."],
  ["quorum", "Two of three sensors must pass. A and B pass, C exceeds 25 °C."],
  ["try", "Handle a failed command and run cleanup."],
  ["wait", "Pause for one second between activities."],
  ["webhook", "Wait for a JSON payload for up to five minutes."],
  ["approval", "Wait for a person to approve the next step."],
  ["subworkflow", "Call a named block of activities in this workflow."],
];

const hub = "https://hub.akoflow.com";

export default function OperatorGallery() {
  const { pathname, search } = useLocation();
  const requested = new URLSearchParams(search).get("operator") || "repeat";
  const [name, detail] =
    examples.find(([id]) => id === requested) ?? examples[2];

  return (
    <section className={styles.panel} aria-label="Workflow operator gallery">
      <nav className={styles.choices} aria-label="Choose an operator">
        {examples.map(([id, description]) => (
          <Link
            key={id}
            to={pathname + "?operator=" + id + "#gallery"}
            title={description}
            aria-current={name === id ? "true" : undefined}
          >
            {id}
          </Link>
        ))}
      </nav>
      <div className={styles.summary} aria-live="polite">
        <strong>{name}</strong>
        <span>{detail}</span>
      </div>
      <iframe
        key={name}
        className={styles.preview}
        title={"AkôFlow Hub preview for " + name}
        src={hub + "/embed/operators/" + name}
        loading="lazy"
        referrerPolicy="strict-origin-when-cross-origin"
        sandbox="allow-scripts allow-same-origin"
      />
      <div className={styles.actions}>
        <a href={"#" + name}>View YAML</a>
        <a href={hub + "/api/v1/operator-examples/" + name + "?download=yaml"}>
          Download YAML
        </a>
        <a
          href={hub + "/operators/" + name}
          target="_blank"
          rel="noopener noreferrer"
        >
          Open in Hub ↗
        </a>
      </div>
    </section>
  );
}
