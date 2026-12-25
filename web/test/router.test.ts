import { describe, expect, it } from "bun:test";
import { href, parseRoute } from "../src/router";

describe("console hash router", () => {
  it("parses overview routes with optional workspace", () => {
    expect(parseRoute("")).toEqual({ view: "overview", workspace: undefined });
    expect(parseRoute("#/")).toEqual({ view: "overview", workspace: undefined });
    expect(parseRoute("#/overview?workspace=team-a")).toEqual({
      view: "overview",
      workspace: "team-a",
    });
  });

  it("parses flat resource routes without a cluster segment", () => {
    expect(parseRoute("#/devboxes")).toEqual({
      view: "resource",
      tab: "devboxes",
      workspace: undefined,
    });
    expect(parseRoute("#/traintasks?workspace=team-a")).toEqual({
      view: "resource",
      tab: "traintasks",
      workspace: "team-a",
    });
    expect(parseRoute("#/resourcepools")).toEqual({
      view: "resource",
      tab: "resourcepools",
      workspace: undefined,
    });
    expect(parseRoute("#/resourcepools?action=create&workspace=team-a")).toEqual({
      view: "resource",
      tab: "resourcepools",
      workspace: "team-a",
      action: "create",
    });
    expect(parseRoute("#/devboxes?workspace=team-a&name=dev-1&cluster=sh-1")).toEqual({
      view: "resource",
      tab: "devboxes",
      workspace: "team-a",
      inspect: "dev-1",
      cluster: "sh-1",
    });
    expect(parseRoute("#/imageprewarms?action=create")).toEqual({
      view: "resource",
      tab: "imageprewarms",
      workspace: undefined,
      action: "create",
    });
  });

  it("parses workspaces, metering, and settings routes", () => {
    // Workspaces are an admin-only resource tab in the kubeport console.
    expect(parseRoute("#/workspaces")).toEqual({
      view: "resource",
      tab: "workspaces",
      workspace: undefined,
    });
    expect(parseRoute("#/metering?workspace=team-a")).toEqual({
      view: "metering",
      tab: undefined,
      workspace: "team-a",
    });
    expect(parseRoute("#/metering/resourceusages?workspace=team-a")).toEqual({
      view: "metering",
      tab: "resourceusages",
      workspace: "team-a",
    });
    expect(parseRoute("#/settings")).toEqual({ view: "settings" });
    expect(parseRoute("#/docs")).toEqual({ view: "docs", workspace: undefined });
    expect(parseRoute("#/docs?workspace=team-a")).toEqual({ view: "docs", workspace: "team-a" });
  });

  it("formats hrefs cleanly with optional cluster and action params", () => {
    expect(href({ view: "overview" })).toBe("#/");
    expect(href({ view: "overview", workspace: "team a" })).toBe("#/?workspace=team%20a");
    expect(href({ view: "resource", tab: "devboxes" })).toBe("#/devboxes");
    expect(href({ view: "resource", tab: "traintasks", workspace: "team-a" })).toBe(
      "#/traintasks?workspace=team-a",
    );
    expect(href({ view: "resource", tab: "resourcepools", cluster: "bj-1", action: "create" })).toBe(
      "#/resourcepools?cluster=bj-1&action=create",
    );
    expect(
      href({ view: "resource", tab: "devboxes", workspace: "team-a", inspect: "dev-1", cluster: "sh-1" }),
    ).toBe("#/devboxes?workspace=team-a&name=dev-1&cluster=sh-1");
    expect(href({ view: "resource", tab: "workspaces" })).toBe("#/workspaces");
    expect(href({ view: "metering" })).toBe("#/metering");
    expect(href({ view: "metering", tab: "resourceusages", workspace: "team-a" })).toBe(
      "#/metering/resourceusages?workspace=team-a",
    );
    expect(href({ view: "settings" })).toBe("#/settings");
    expect(href({ view: "docs" })).toBe("#/docs");
    expect(href({ view: "docs", workspace: "team-a" })).toBe("#/docs?workspace=team-a");
  });
});
