import type { SidebarsConfig } from "@docusaurus/plugin-content-docs";

const sidebar: SidebarsConfig = {
  apisidebar: [
    {
      type: "doc",
      id: "api-reference/rest/node-performance-api",
    },
    {
      type: "category",
      label: "Scorecards",
      link: {
        type: "doc",
        id: "api-reference/rest/scorecards",
      },
      items: [
        {
          type: "doc",
          id: "api-reference/rest/get-scorecard",
          label: "Get both scorecards (7-day and 30-day) of one node (GetScorecard)",
          className: "api-method get",
        },
        {
          type: "doc",
          id: "api-reference/rest/list-scorecards-by-grade",
          label: "List the scorecards whose current grade matches (ListScorecardsByGrade)",
          className: "api-method get",
        },
      ],
    },
    {
      type: "category",
      label: "Reports",
      link: {
        type: "doc",
        id: "api-reference/rest/reports",
      },
      items: [
        {
          type: "doc",
          id: "api-reference/rest/get-scorecard-history-report",
          label: "Scorecard history per node, window and UTC day",
          className: "api-method get",
        },
        {
          type: "doc",
          id: "api-reference/rest/get-grade-mix-report",
          label: "Nodes per grade per UTC day (30d window)",
          className: "api-method get",
        },
        {
          type: "doc",
          id: "api-reference/rest/get-tier-eligibility-report",
          label: "Fast-tier suspensions and reinstatements per UTC day",
          className: "api-method get",
        },
        {
          type: "doc",
          id: "api-reference/rest/get-threshold-breaches-report",
          label: "Threshold breaches per metric and UTC day",
          className: "api-method get",
        },
        {
          type: "doc",
          id: "api-reference/rest/get-report-freshness",
          label: "How far the analytics projection is behind",
          className: "api-method get",
        },
      ],
    },
  ],
};

export default sidebar.apisidebar;
