// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"encoding/json"
	"testing"
)

func TestADFToMarkdown(t *testing.T) {
	adf := map[string]any{
		"type":    "doc",
		"version": 1,
		"content": []map[string]any{
			{
				"type": "paragraph",
				"content": []map[string]any{
					{
						"type": "text",
						"text": "these are instructions",
					},
				},
			},
		},
	}

	err := json.Unmarshal([]byte(bigcomment), &adf)
	if err != nil {
		t.Fatal(err)
	}

	want := "h1. Heading\n\nh2. Subheading\n\n[link to nowhere|http://nowhere]\n\nText in *Bold* and _Italic_ and *_Bold Italic_* and +Underline+ and -Strikethrough- and Text^superscript^ and Test~subscript~.\n\n* Bullet\n* Bullet\n* Bullet\n\n# Numbers\n# Numbers\n# Numbers\n\n{code:go}This is a Go code snippet with { braces }{code}\n\n{quote}this is a block quote with { braces } and \\{quote}\n\nthis is another line{quote}\n\n||*Table header*||*Table header*||*Table header*||\n||row header|cell|cell|\n||row header|# numbered list starting at 5\n# next one|* bulleted cell\n* bulleted cell|\n\nThis is a rule\n\n----"
	got, err := ADFToWikiMarkup(adf)
	if err != nil {
		t.Fatal(err)
	}

	if got != want {
		t.Errorf("got %q\n\n expected %q", got, want)
	}
}

func TestADFPanelAndTextColor(t *testing.T) {
	tests := []struct {
		name string
		adf  map[string]any
		want string
	}{
		{
			name: "panel info",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type":  "panel",
						"attrs": map[string]any{"panelType": "info"},
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{"type": "text", "text": "content"},
								},
							},
						},
					},
				},
			},
			want: "{info}content{info}",
		},
		{
			name: "panel warning",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type":  "panel",
						"attrs": map[string]any{"panelType": "warning"},
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{"type": "text", "text": "content"},
								},
							},
						},
					},
				},
			},
			want: "{warning}content{warning}",
		},
		{
			name: "panel success maps to tip",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type":  "panel",
						"attrs": map[string]any{"panelType": "success"},
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{"type": "text", "text": "content"},
								},
							},
						},
					},
				},
			},
			want: "{tip}content{tip}",
		},
		{
			name: "textColor mark",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type": "paragraph",
						"content": []any{
							map[string]any{
								"type": "text",
								"text": "text",
								"marks": []any{
									map[string]any{
										"type":  "textColor",
										"attrs": map[string]any{"color": "#ff0000"},
									},
								},
							},
						},
					},
				},
			},
			want: "{color:#ff0000}text{color}",
		},
		{
			name: "textColor and strong marks combined",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type": "paragraph",
						"content": []any{
							map[string]any{
								"type": "text",
								"text": "text",
								"marks": []any{
									map[string]any{"type": "strong"},
									map[string]any{
										"type":  "textColor",
										"attrs": map[string]any{"color": "#ff0000"},
									},
								},
							},
						},
					},
				},
			},
			want: "{color:#ff0000}*text*{color}",
		},
		{
			name: "expand with title",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type":  "expand",
						"attrs": map[string]any{"title": "Click to expand"},
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{"type": "text", "text": "content"},
								},
							},
						},
					},
				},
			},
			want: "{expand:Click to expand}content{expand}",
		},
		{
			name: "expand with empty title",
			adf: map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []any{
					map[string]any{
						"type":  "expand",
						"attrs": map[string]any{"title": ""},
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{"type": "text", "text": "content"},
								},
							},
						},
					},
				},
			},
			want: "{expand:}content{expand}",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ADFToWikiMarkup(tt.adf)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

var bigcomment = `
{
            "type": "doc",
            "version": 1,
            "content": [
              {
                "type": "heading",
                "attrs": {
                  "level": 1
                },
                "content": [
                  {
                    "type": "text",
                    "text": "Heading"
                  }
                ]
              },
              {
                "type": "heading",
                "attrs": {
                  "level": 2
                },
                "content": [
                  {
                    "type": "text",
                    "text": "Subheading"
                  }
                ]
              },
              {
                "type": "paragraph",
                "content": [
                  {
                    "type": "text",
                    "text": "link to nowhere",
                    "marks": [
                      {
                        "type": "link",
                        "attrs": {
                          "href": "http://nowhere"
                        }
                      }
                    ]
                  }
                ]
              },
              {
                "type": "paragraph",
                "content": [
                  {
                    "type": "text",
                    "text": "Text in "
                  },
                  {
                    "type": "text",
                    "text": "Bold",
                    "marks": [
                      {
                        "type": "strong"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and "
                  },
                  {
                    "type": "text",
                    "text": "Italic",
                    "marks": [
                      {
                        "type": "em"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and "
                  },
                  {
                    "type": "text",
                    "text": "Bold Italic",
                    "marks": [
                      {
                        "type": "em"
                      },
                      {
                        "type": "strong"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and "
                  },
                  {
                    "type": "text",
                    "text": "Underline",
                    "marks": [
                      {
                        "type": "underline"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and "
                  },
                  {
                    "type": "text",
                    "text": "Strikethrough",
                    "marks": [
                      {
                        "type": "strike"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and Text"
                  },
                  {
                    "type": "text",
                    "text": "superscript",
                    "marks": [
                      {
                        "attrs": {
                          "type": "sup"
                        },
                        "type": "subsup"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": " and Test"
                  },
                  {
                    "type": "text",
                    "text": "subscript",
                    "marks": [
                      {
                        "attrs": {
                          "type": "sub"
                        },
                        "type": "subsup"
                      }
                    ]
                  },
                  {
                    "type": "text",
                    "text": "."
                  }
                ]
              },
              {
                "type": "bulletList",
                "content": [
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Bullet"
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Bullet"
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Bullet"
                          }
                        ]
                      }
                    ]
                  }
                ]
              },
              {
                "type": "orderedList",
                "attrs": {
                  "order": 1
                },
                "content": [
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Numbers"
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Numbers"
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "listItem",
                    "content": [
                      {
                        "type": "paragraph",
                        "content": [
                          {
                            "type": "text",
                            "text": "Numbers"
                          }
                        ]
                      }
                    ]
                  }
                ]
              },
              {
                "type": "codeBlock",
                "attrs": {
                  "language": "go"
                },
                "content": [
                  {
                    "type": "text",
                    "text": "This is a Go code snippet with { braces }"
                  }
                ]
              },
              {
                "type": "blockquote",
                "content": [
                  {
                    "type": "paragraph",
                    "content": [
                      {
                        "type": "text",
                        "text": "this is a block quote with { braces } and {quote}"
                      }
                    ]
                  },
                  {
                    "type": "paragraph",
                    "content": [
                      {
                        "type": "text",
                        "text": "this is another line"
                      }
                    ]
                  }
                ]
              },
              {
                "type": "table",
                "attrs": {
                  "isNumberColumnEnabled": false,
                  "layout": "align-start",
                  "localId": "2c1601cb-079f-47e8-9bdf-c4f19cbfa40c"
                },
                "content": [
                  {
                    "type": "tableRow",
                    "content": [
                      {
                        "type": "tableHeader",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "Table header",
                                "marks": [
                                  {
                                    "type": "strong"
                                  }
                                ]
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableHeader",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "Table header",
                                "marks": [
                                  {
                                    "type": "strong"
                                  }
                                ]
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableHeader",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "Table header",
                                "marks": [
                                  {
                                    "type": "strong"
                                  }
                                ]
                              }
                            ]
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "tableRow",
                    "content": [
                      {
                        "type": "tableHeader",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "row header"
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableCell",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "cell"
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableCell",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "cell"
                              }
                            ]
                          }
                        ]
                      }
                    ]
                  },
                  {
                    "type": "tableRow",
                    "content": [
                      {
                        "type": "tableHeader",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "paragraph",
                            "content": [
                              {
                                "type": "text",
                                "text": "row header"
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableCell",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "orderedList",
                            "attrs": {
                              "order": 5
                            },
                            "content": [
                              {
                                "type": "listItem",
                                "content": [
                                  {
                                    "type": "paragraph",
                                    "content": [
                                      {
                                        "type": "text",
                                        "text": "numbered list starting at 5"
                                      }
                                    ]
                                  }
                                ]
                              },
                              {
                                "type": "listItem",
                                "content": [
                                  {
                                    "type": "paragraph",
                                    "content": [
                                      {
                                        "type": "text",
                                        "text": "next one"
                                      }
                                    ]
                                  }
                                ]
                              }
                            ]
                          }
                        ]
                      },
                      {
                        "type": "tableCell",
                        "attrs": {

                        },
                        "content": [
                          {
                            "type": "bulletList",
                            "content": [
                              {
                                "type": "listItem",
                                "content": [
                                  {
                                    "type": "paragraph",
                                    "content": [
                                      {
                                        "type": "text",
                                        "text": "bulleted cell"
                                      }
                                    ]
                                  }
                                ]
                              },
                              {
                                "type": "listItem",
                                "content": [
                                  {
                                    "type": "paragraph",
                                    "content": [
                                      {
                                        "type": "text",
                                        "text": "bulleted cell"
                                      }
                                    ]
                                  }
                                ]
                              }
                            ]
                          }
                        ]
                      }
                    ]
                  }
                ]
              },
              {
                "type": "paragraph",
                "content": [
                  {
                    "type": "text",
                    "text": "This is a rule"
                  }
                ]
              },
              {
                "type": "rule"
              }
            ]
          }`
