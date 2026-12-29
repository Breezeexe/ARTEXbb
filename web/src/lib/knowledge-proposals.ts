import { ApiError } from "@/lib/api-fetch";
import {
  isKnowledgeInput,
  type KnowledgeInput,
  type KnowledgeNote,
  knowledgeRequest,
  parseKnowledgeNote,
} from "@/lib/knowledge";

export interface KnowledgeProposalSummary {
  id: number;
  note_id: number | null;
  title: string;
}

export interface KnowledgeProposal {
  id: number;
  current: KnowledgeNote | null;
  proposed: KnowledgeInput;
  stale: boolean;
}

const collection = "/knowledge/proposals";
const invalidResponse = () => new ApiError("Invalid knowledge proposal response", 500);
const validId = (id: number) => Number.isSafeInteger(id) && id > 0;

function isSummary(summary: KnowledgeProposalSummary | null) {
  return (
    summary !== null &&
    validId(summary.id) &&
    typeof summary.title === "string" &&
    (summary.note_id === null || validId(summary.note_id))
  );
}

export const knowledgeProposalsApi = {
  async list(signal: AbortSignal): Promise<KnowledgeProposalSummary[]> {
    const data = await knowledgeRequest(collection, signal);
    if (!Array.isArray(data) || !data.every(isSummary)) throw invalidResponse();
    return data;
  },
  async get(summary: KnowledgeProposalSummary, signal: AbortSignal): Promise<KnowledgeProposal> {
    const data = await knowledgeRequest(`${collection}/${summary.id}`, signal);
    if (data?.id !== summary.id || typeof data.stale !== "boolean" || !isKnowledgeInput(data.proposed)) {
      throw invalidResponse();
    }
    if (summary.note_id === null) {
      if (data.current !== null || data.stale) throw invalidResponse();
    } else {
      parseKnowledgeNote(data.current, summary.note_id);
    }
    return data;
  },
  async accept(proposal: KnowledgeProposal, signal: AbortSignal) {
    const body = proposal.current ? { expected_updated_at: proposal.current.updated_at } : {};
    const note = await knowledgeRequest(`${collection}/${proposal.id}/accept`, signal, "POST", body);
    return parseKnowledgeNote(note, proposal.current?.id);
  },
  async reject(id: number, signal: AbortSignal) {
    await knowledgeRequest(`${collection}/${id}/reject`, signal, "POST", {});
  },
};
