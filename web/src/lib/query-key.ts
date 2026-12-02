import { hashKey, type QueryKey } from "@tanstack/react-query";
import { getTarget } from "./api";

/**
 * Data from different computers never mixes: every query is cached per
 * computer being managed. Only sign-in state and the list of computers are
 * the same whichever one is selected.
 */
export const queryKeyHashFn = (key: QueryKey): string => (key[0] === "auth" || key[0] === "mesh" ? hashKey(key) : hashKey([getTarget(), ...key]));
